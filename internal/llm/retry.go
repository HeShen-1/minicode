// retry.go — 模型调用的瞬时错误重试(#63;调研:docs/agent-retry-research.md)。
// 重试是横切关注点,不进两个适配器:NewProvider 用装饰器把策略套在裸模型外面,
// 适配器只管协议。裸构造函数(NewAnthropic / NewOpenAICompat)不带重试,
// 适配器自身的测试与错误文案不受影响。
//
// 三条设计口径(三家做法的交集):
//   - 只重试已知的瞬时错误。认不准的一律立刻上抛:重试一个确定性错误只会把
//     「马上报错」变成「干等三分钟再报错」。
//   - 流式只在还没向调用方交出正文、思考或工具调用时重试,有输出后原样上抛——重放会让
//     界面上出现半截重复的内容。
//   - 等待可被调用方的 ctx 打断:Ctrl-C 之后不再多发一次请求。
package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"math/rand/v2"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// DefaultRetries 产品缺省的重试次数(不含首次),与 Claude Code / OpenCode 的默认对齐。
const DefaultRetries = 10

const (
	retryBaseDelay = time.Second // 首次重试前的基础等待,之后逐次翻倍
	retryMaxDelay  = 30 * time.Second
	// retryHintMax 服务端等待提示的上限:超过它意味着长时间停摆或额度重置,
	// 干等不如立刻报错(pi 的口径)。
	retryHintMax = 60 * time.Second
)

// RetryNotice 一次重试的现场:进度行据此告诉用户「在等模型恢复」,而不是像卡死。
type RetryNotice struct {
	Attempt int           // 第几次重试(从 1 起)
	Max     int           // 最多重试几次
	Delay   time.Duration // 这次等多久
	Reason  string        // 短原因:"HTTP 529" / "连接中断"
}

// String 单行摘要:「HTTP 529,3s 后重试 2/10」(plain 与各主题共用同一句话)。
func (n RetryNotice) String() string {
	wait := n.Delay.Round(time.Second)
	if wait < time.Second {
		wait = time.Second
	}
	return fmt.Sprintf("%s,%s 后重试 %d/%d", n.Reason, wait, n.Attempt, n.Max)
}

// RetryPolicy 重试策略。Max 是最多重试次数(不含首次),0 = 不重试。
// Notify 每次决定重试时被调用,nil = 静默;调用方也可以按次用 WithRetryNotify
// 挂到 ctx 上(同一个模型被多个子代理共用时,通知不能存在模型里)。
type RetryPolicy struct {
	Max    int
	Notify func(RetryNotice)

	baseDelay, maxDelay time.Duration // 零值 = 默认;测试调小
}

// StatusError 带 HTTP 状态与服务端等待提示的失败。Message 是已经含协议前缀的
// 完整文案(openai-compat 的历史文案逐字节不变);anthropic 的失败由 SDK 自带
// 同款信息,分类时两种形状都认。
type StatusError struct {
	Status          int
	Message         string
	Body            string        // 响应体原文(截断至前 8 KiB):额度/超窗的判定依据
	RetryAfter      time.Duration // 服务端要求的最短等待;0 = 没说
	ShouldRetry     *bool         // x-should-retry 头;nil = 按状态码判
	Classified      bool          // 已在截断前对完整响应体完成权威分类；true 时不再回退重扫截断后的 Body/Message
	QuotaExhausted  bool          // 截断前从完整响应体（含 JSON 解码归一化）识别出的额度耗尽信号
	ContextOverflow bool          // 截断前从完整响应体（含 JSON 解码归一化）识别出的上下文超窗信号
	RateLimited     bool          // 截断前从完整响应体识别出的显式限流/TPM 语义（防止误判为超窗）
}

func (e *StatusError) Error() string { return e.Message }

// NewStatusError 由非 200 或 HTTP 200 错误信封组装 StatusError:文案与等待提示都从响应里来。
// 在截断 Body 至 8 KiB 前先对完整响应体做 JSON 解码与信号归一化，既不让大页面撑大错误对象，
// 也不会因 >8 KiB 截断、空白填充或 \uXXXX 转义丢失 1308/1261/rate_limit_exceeded。
func NewStatusError(status int, body []byte, message string, header http.Header) *StatusError {
	var classified, quota, overflow, rateLimited bool
	if len(body) > 0 {
		quota, overflow, rateLimited = decodeNormalizedErrorSignals(body)
		classified = true
	}
	if len(body) > 8192 {
		body = body[:8192]
	}
	e := &StatusError{
		Status:          status,
		Body:            string(body),
		Message:         message,
		RetryAfter:      retryAfterOf(header, time.Now()),
		Classified:      classified,
		QuotaExhausted:  quota,
		ContextOverflow: overflow,
		RateLimited:     rateLimited,
	}
	switch strings.ToLower(header.Get("x-should-retry")) {
	case "true":
		yes := true
		e.ShouldRetry = &yes
	case "false":
		no := false
		e.ShouldRetry = &no
	}
	return e
}

// retryAfterOf 读服务端的等待提示:retry-after-ms 优先,其次 Retry-After
// (秒数或 HTTP 日期)。读不出来按没说处理。
func retryAfterOf(h http.Header, now time.Time) time.Duration {
	if ms, err := strconv.ParseFloat(strings.TrimSpace(h.Get("retry-after-ms")), 64); err == nil && ms > 0 {
		return time.Duration(ms * float64(time.Millisecond))
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		return max(0, time.Duration(secs)*time.Second)
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(0, at.Sub(now))
	}
	return 0
}

// action 一次失败之后的处置。
type action int

const (
	actStop    action = iota // 确定性错误、已取消、次数用尽:原样上抛
	actRetry                 // 等一会儿再发一次
	actTooLong               // 服务端要求的等待超过上限:上抛并说明
)

// quotaSignal 额度类 429 的特征:套餐或余额用尽时中转也回 429,但那不是限流,
// 重试等到额度重置才有用。智谱 1308 是套餐额度(pi 同样点名不重试)。
var quotaSignal = regexp.MustCompile(`(?i)"code"\s*:\s*"?1308(?:[^0-9]|$)|insufficient_quota|quota exceeded|out of budget|billing|usage limit`)

// plan 判定一次失败该怎么处理。调用方的 ctx 已经结束就什么都不做:
// 取消不是错误,是用户按了 Ctrl-C。
func plan(ctx context.Context, err error) (action, time.Duration) {
	if err == nil || ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return actStop, 0
	}
	if status, body, hint, forced, ok := httpFailure(err); ok {
		if forced != nil {
			if !*forced {
				return actStop, 0
			}
		} else {
			var ae *anthropic.Error
			switch {
			// SSE 建连后才报告的过载仍带 HTTP 200，只认 SDK 解析出的错误类型。
			case status == http.StatusOK && errors.As(err, &ae) && ae.Type() == "overloaded_error":
			case status == http.StatusRequestTimeout || status == http.StatusConflict:
			case status == http.StatusTooManyRequests:
				var se *StatusError
				if errors.As(err, &se) && se.Classified {
					if se.QuotaExhausted {
						return actStop, 0
					}
					break
				}
				if quota, _, _ := decodeNormalizedErrorSignals([]byte(body)); quota {
					return actStop, 0
				}
			case status >= http.StatusInternalServerError:
			default:
				return actStop, 0
			}
		}
		if hint > retryHintMax {
			return actTooLong, hint
		}
		return actRetry, hint
	}
	if transient(err) {
		return actRetry, 0
	}
	return actStop, 0
}

// httpFailure 从错误里取 HTTP 失败的要素;ok=false 表示不是带状态码的失败。
func httpFailure(err error) (status int, body string, hint time.Duration, forced *bool, ok bool) {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status, se.Body, se.RetryAfter, se.ShouldRetry, true
	}
	var ae *anthropic.Error
	if errors.As(err, &ae) {
		if ae.Response != nil {
			hint = retryAfterOf(ae.Response.Header, time.Now())
			switch strings.ToLower(ae.Response.Header.Get("x-should-retry")) {
			case "true":
				yes := true
				forced = &yes
			case "false":
				no := false
				forced = &no
			}
		}
		if ae.StatusCode == 0 && ae.Response != nil {
			return ae.Response.StatusCode, ae.RawJSON(), hint, forced, true
		}
		return ae.StatusCode, ae.RawJSON(), hint, forced, true
	}
	return 0, "", 0, nil, false
}

// transient 连接层的瞬时错误:连接被重置、读到一半断掉、单次尝试超时。
// 连接被拒绝与 DNS 解析失败不在此列——那是配置或服务没起来,应当立刻报出来。
func transient(err error) bool {
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return false
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded)
}

// reasonOf 进度行里的短原因。
func reasonOf(err error) string {
	if status, _, _, _, ok := httpFailure(err); ok {
		return "HTTP " + strconv.Itoa(status)
	}
	return "连接中断"
}

// delay 第 attempt 次重试(attempt 从 0 起)前等多久:基础等待逐次翻倍、封顶,
// 抖动只缩短不拉长(最坏等待有界);服务端给了提示就取两者的较大值。
func (p RetryPolicy) delay(attempt int, hint time.Duration) time.Duration {
	base, ceiling := p.baseDelay, p.maxDelay
	if base <= 0 {
		base = retryBaseDelay
	}
	if ceiling <= 0 {
		ceiling = retryMaxDelay
	}
	d := base
	for i := 0; i < attempt && d < ceiling; i++ {
		d *= 2
	}
	d = min(d, ceiling)
	if quarter := d / 4; quarter > 0 {
		d -= rand.N(quarter)
	}
	return max(d, hint)
}

// retryState 一次模型调用的重试计数:非流式与流式共用。
type retryState struct {
	ctx     context.Context
	policy  RetryPolicy
	attempt int // 已重试的次数
}

// wait 决定失败后是否重试:重试则通知、睡到点并返回 true;不重试时给出最终错误
// (通常就是原错误,服务端等待要求超限时附一句说明)。
func (s *retryState) wait(err error) (retry bool, final error) {
	what, hint := plan(s.ctx, err)
	switch what {
	case actTooLong:
		return false, fmt.Errorf("%w;服务端要求等待 %s 后再试,超过上限 %s,不再重试", err, hint.Round(time.Second), retryHintMax)
	case actStop:
		return false, err
	}
	if s.attempt >= s.policy.Max {
		return false, err
	}
	delay := s.policy.delay(s.attempt, hint)
	s.attempt++
	if s.policy.Notify != nil {
		s.policy.Notify(RetryNotice{Attempt: s.attempt, Max: s.policy.Max, Delay: delay, Reason: reasonOf(err)})
	}
	select {
	case <-s.ctx.Done():
		return false, s.ctx.Err()
	case <-time.After(delay):
	}
	return true, nil
}

// ===== 装饰器 =====

type retryNotifyKey struct{}

// WithRetryNotify 把重试通知挂到 ctx 上:这次调用里的每次重试都会调 fn。
// 挂在 ctx 而不是模型上——同一个模型实例会被并发的子代理共用,通知属于「这一次调用」。
func WithRetryNotify(ctx context.Context, fn func(RetryNotice)) context.Context {
	return context.WithValue(ctx, retryNotifyKey{}, fn)
}

// RetryNotifier 取出 ctx 上的重试通知;没挂返回 nil。
func RetryNotifier(ctx context.Context) func(RetryNotice) {
	fn, _ := ctx.Value(retryNotifyKey{}).(func(RetryNotice))
	return fn
}

// retried 给裸模型套上重试策略。
type retried struct {
	inner  LanguageModel
	policy RetryPolicy
}

func (r *retried) state(ctx context.Context) *retryState {
	p := r.policy
	if fn := RetryNotifier(ctx); fn != nil {
		p.Notify = fn
	}
	return &retryState{ctx: ctx, policy: p}
}

func (s *retryState) attemptContext() context.Context {
	if s.attempt == 0 {
		return s.ctx
	}
	return context.WithValue(s.ctx, retryAttemptKey{}, true)
}

func (r *retried) Generate(ctx context.Context, system string, tools []ToolInfo, msgs []Message, opts map[string]any) (Result, error) {
	s := r.state(ctx)
	for {
		res, err := r.inner.Generate(s.attemptContext(), system, tools, msgs, opts)
		if err == nil {
			return res, nil
		}
		if retry, final := s.wait(err); !retry {
			return res, final
		}
	}
}

// GenerateStream 请求级失败(建连/非 200)在返回前重试完;流中途的失败在迭代时
// 判定——尚无实际输出才可重开,否则原样上抛。两段共用同一份重试计数。
func (r *retried) GenerateStream(ctx context.Context, system string, tools []ToolInfo, msgs []Message, opts map[string]any) (iter.Seq[StreamEvent], error) {
	s := r.state(ctx)
	open := func() (iter.Seq[StreamEvent], error) {
		return r.inner.GenerateStream(s.attemptContext(), system, tools, msgs, opts)
	}
	seq, err := open()
	for err != nil {
		if retry, final := s.wait(err); !retry {
			return nil, final
		}
		seq, err = open()
	}
	return func(yield func(StreamEvent) bool) {
		for {
			if !s.pump(seq, yield) {
				return
			}
			next, err := open()
			for err != nil {
				if retry, final := s.wait(err); !retry {
					yield(StreamEvent{Kind: EventError, Err: final})
					return
				}
				next, err = open()
			}
			seq = next
		}
	}, nil
}

// pump 返回 true 表示应重开流。首段输出之前只暂存最新累计用量；遇到流中途错误时
// 先跳出 range 让内层 accounted 完成本次失败尝试的 defer 记账与审计并关闭响应体，
// 再触发 RetryNotify 与退避等待，防止重试通知提前改写失败尝试的审计定位与捕获态。
func (s *retryState) pump(seq iter.Seq[StreamEvent], yield func(StreamEvent) bool) bool {
	var pending StreamEvent
	var retryErr error
	emitted := false
	for ev := range seq {
		if !emitted {
			switch ev.Kind {
			case EventUsage:
				pending = ev
				continue
			case EventError:
				retryErr = ev.Err
			case EventTextDelta, EventThinkingDelta, EventThinking, EventToolCall:
				emitted = true
			}
			if retryErr != nil {
				break
			}
			if pending.Kind == EventUsage && !yield(pending) {
				return false
			}
			pending = StreamEvent{}
		}
		if !yield(ev) || ev.Kind == EventError || ev.Kind == EventDone {
			return false
		}
	}
	if retryErr == nil {
		return false
	}
	retry, final := s.wait(retryErr)
	if retry {
		return true
	}
	if pending.Kind == EventUsage && !yield(pending) {
		return false
	}
	yield(StreamEvent{Kind: EventError, Err: final})
	return false
}
