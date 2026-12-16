package llm

import (
	"context"
	"errors"
	"io"
	"iter"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// #63:工厂缺省套上重试装饰器(两协议只有这一处策略);WithRetries(0) 关闭,
// 返回裸适配器;负数点名报错。
func TestNewProviderRetryWiring(t *testing.T) {
	m, err := NewProvider("anthropic", "glm-5.3-flash", "", "")
	if err != nil {
		t.Fatalf("got %v", err)
	}
	if r, ok := m.(*retried); !ok || r.policy.Max != DefaultRetries {
		t.Fatalf("default must wrap with %d retries, got %T %+v", DefaultRetries, m, m)
	}
	m, err = NewProvider("anthropic", "glm-5.3-flash", "", "", WithRetries(20))
	if r, ok := m.(*retried); err != nil || !ok || r.policy.Max != 20 {
		t.Fatalf("WithRetries(20) must win, got %T %+v err=%v", m, m, err)
	}
	if _, err := NewProvider("anthropic", "m", "", "", WithRetries(-1)); err == nil || !strings.Contains(err.Error(), "重试次数") {
		t.Fatalf("negative retries must be rejected, got %v", err)
	}
}

// ===== 分类:只重试已知的瞬时错误 =====

func TestPlanClassifies(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name string
		err  error
		want action
	}{
		{"529 过载", &StatusError{Status: 529}, actRetry},
		{"anthropic 503", &anthropic.Error{StatusCode: 503}, actRetry},
		{"临时 429", &StatusError{Status: 429}, actRetry},
		{"408 / 409", &StatusError{Status: 409}, actRetry},
		{"智谱 1308 是 429 但属于套餐额度", &StatusError{Status: 429, Body: `{"error":{"code":"1308","message":"额度用尽"}}`}, actStop},
		{"OpenAI insufficient_quota", &StatusError{Status: 429, Body: `{"error":{"code":"insufficient_quota"}}`}, actStop},
		{"401 鉴权", &StatusError{Status: 401}, actStop},
		{"400 上下文超长", &StatusError{Status: 400}, actStop},
		{"404 模型不存在", &StatusError{Status: 404}, actStop},
		{"x-should-retry: false 压过 529", &StatusError{Status: 529, ShouldRetry: &no}, actStop},
		{"x-should-retry: true 压过 400", &StatusError{Status: 400, ShouldRetry: &yes}, actRetry},
		{"连接被重置", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, actRetry},
		{"读到一半断掉", io.ErrUnexpectedEOF, actRetry},
		{"建连后对端直接关闭", &url.Error{Op: "Post", URL: "https://x", Err: io.EOF}, actRetry},
		{"单次尝试超时", context.DeadlineExceeded, actRetry},
		{"连接被拒绝是配置错误", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, actStop},
		{"DNS 失败是配置错误", &net.DNSError{Err: "no such host", Name: "x"}, actStop},
		{"响应解析失败不是瞬时错误", errors.New("openai-compat: 响应不是合法 JSON"), actStop},
	} {
		if got, _ := plan(context.Background(), tc.err); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}

	// 调用方取消之后什么都不做:取消不是错误,是用户按了 Ctrl-C
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if got, _ := plan(canceled, &StatusError{Status: 529}); got != actStop {
		t.Errorf("canceled caller must stop, got %v", got)
	}
	if got, _ := plan(context.Background(), context.Canceled); got != actStop {
		t.Errorf("context.Canceled must stop, got %v", got)
	}
}

// 服务端要求等得太久(停摆或额度重置)就不再重试,并把提示带出来。
func TestPlanStopsWhenServerHintTooLong(t *testing.T) {
	got, hint := plan(context.Background(), &StatusError{Status: 529, RetryAfter: 90 * time.Second})
	if got != actTooLong || hint != 90*time.Second {
		t.Fatalf("got %v hint=%s", got, hint)
	}
	if got, _ := plan(context.Background(), &StatusError{Status: 529, RetryAfter: 30 * time.Second}); got != actRetry {
		t.Fatalf("hint within the cap must retry, got %v", got)
	}
}

func TestRetryAfterHeader(t *testing.T) {
	millis := http.Header{"Retry-After-Ms": []string{"1500"}}
	if d := retryAfterOf(millis, time.Now()); d != 1500*time.Millisecond {
		t.Errorf("retry-after-ms: got %s", d)
	}
	if d := retryAfterOf(http.Header{"Retry-After": []string{"7"}}, time.Now()); d != 7*time.Second {
		t.Errorf("Retry-After seconds: got %s", d)
	}
	now := time.Now()
	at := now.Add(30 * time.Second).UTC().Format(http.TimeFormat)
	if d := retryAfterOf(http.Header{"Retry-After": []string{at}}, now); d < 29*time.Second || d > 30*time.Second {
		t.Errorf("Retry-After date: got %s", d)
	}
	if d := retryAfterOf(http.Header{"Retry-After": []string{"soon"}}, now); d != 0 {
		t.Errorf("garbage: got %s", d)
	}
	if d := retryAfterOf(nil, now); d != 0 {
		t.Errorf("nil header: got %s", d)
	}
}

// ===== 退避:逐次翻倍、封顶、抖动只缩短 =====

func TestRetryDelayBackoff(t *testing.T) {
	p := RetryPolicy{Max: 10}
	var total time.Duration
	for attempt := range 10 {
		d := p.delay(attempt, 0)
		want := min(time.Duration(1)<<attempt*time.Second, retryMaxDelay)
		if d > want || d <= want-want/4 {
			t.Fatalf("attempt %d: got %s, want within (%s, %s]", attempt, d, want-want/4, want)
		}
		total += d
	}
	// 1+2+4+8+16,之后每次封顶 30s:10 次重试最坏等 181s
	if bound := 31*time.Second + 5*retryMaxDelay; total > bound {
		t.Fatalf("10 retries must wait at most %s, got %s", bound, total)
	}
	if d := p.delay(40, 0); d > retryMaxDelay {
		t.Fatalf("late attempts stay capped, got %s", d)
	}
	if d := p.delay(0, 20*time.Second); d != 20*time.Second {
		t.Fatalf("a longer server hint wins, got %s", d)
	}
	fast := RetryPolicy{baseDelay: time.Millisecond, maxDelay: 4 * time.Millisecond}
	if d := fast.delay(10, 0); d > 4*time.Millisecond {
		t.Fatalf("maxDelay caps late attempts, got %s", d)
	}
}

// ===== 装饰器 =====

// openFail 请求级失败的剧本标记:GenerateStream 不打开流,直接返回这个错误。
const openFail = "__open__"

// flakyModel 按剧本失败:Generate 依次吐出 fail 里的错误再成功;
// GenerateStream 每次 open 取一组事件(首事件是 openFail 则直接返回其 Err)。
type flakyModel struct {
	calls   atomic.Int32
	opens   atomic.Int32
	fail    []error
	text    string
	streams [][]StreamEvent
}

func (m *flakyModel) Generate(context.Context, string, []ToolInfo, []Message, map[string]any) (Result, error) {
	m.calls.Add(1)
	if len(m.fail) > 0 {
		err := m.fail[0]
		m.fail = m.fail[1:]
		return Result{}, err
	}
	return Result{Text: m.text}, nil
}

func (m *flakyModel) GenerateStream(context.Context, string, []ToolInfo, []Message, map[string]any) (iter.Seq[StreamEvent], error) {
	m.opens.Add(1)
	if len(m.streams) == 0 {
		return nil, errors.New("剧本耗尽")
	}
	evs := m.streams[0]
	m.streams = m.streams[1:]
	if len(evs) > 0 && evs[0].Kind == openFail {
		return nil, evs[0].Err
	}
	return func(yield func(StreamEvent) bool) {
		for _, ev := range evs {
			if !yield(ev) {
				return
			}
		}
	}, nil
}

// fastRetry 毫秒级退避的策略:测试不等真实秒数。
func fastRetry(max int) RetryPolicy {
	return RetryPolicy{Max: max, baseDelay: time.Millisecond, maxDelay: 2 * time.Millisecond}
}

func overloaded() error { return &StatusError{Status: 529, Message: "HTTP 529: overloaded"} }

func collect(t *testing.T, seq iter.Seq[StreamEvent]) []StreamEvent {
	t.Helper()
	var out []StreamEvent
	for ev := range seq {
		out = append(out, ev)
	}
	return out
}

func TestRetriedGenerateRecoversThenGivesUp(t *testing.T) {
	inner := &flakyModel{fail: []error{overloaded(), &StatusError{Status: 503}}, text: "ok"}
	res, err := (&retried{inner: inner, policy: fastRetry(3)}).Generate(context.Background(), "s", nil, nil, nil)
	if err != nil || res.Text != "ok" || inner.calls.Load() != 3 {
		t.Fatalf("must ride out two transient failures: res=%+v err=%v calls=%d", res, err, inner.calls.Load())
	}

	inner = &flakyModel{fail: []error{overloaded(), overloaded(), overloaded(), overloaded()}}
	_, err = (&retried{inner: inner, policy: fastRetry(2)}).Generate(context.Background(), "s", nil, nil, nil)
	var se *StatusError
	if !errors.As(err, &se) || se.Status != 529 || inner.calls.Load() != 3 {
		t.Fatalf("must stop after Max retries with the last error: err=%v calls=%d", err, inner.calls.Load())
	}
}

// 确定性错误立刻上抛:重试它只会把「马上报错」变成「干等再报错」。
func TestRetriedGenerateFailsFastOnDeterministicError(t *testing.T) {
	for _, err := range []error{
		&StatusError{Status: 400, Message: "HTTP 400"},
		&StatusError{Status: 429, Body: `{"error":{"code":"1308"}}`},
		errors.New("openai-compat: 响应不是合法 JSON"),
	} {
		inner := &flakyModel{fail: []error{err, err}}
		started := time.Now()
		if _, got := (&retried{inner: inner, policy: RetryPolicy{Max: 10}}).Generate(context.Background(), "s", nil, nil, nil); got != err {
			t.Errorf("want the original error, got %v", got)
		}
		if inner.calls.Load() != 1 || time.Since(started) > 500*time.Millisecond {
			t.Errorf("%v: must not retry (calls=%d)", err, inner.calls.Load())
		}
	}
}

// 通知挂在 ctx 上:同一次调用的每次重试都报,且压过策略自带的 Notify。
func TestRetriedNotifyComesFromContext(t *testing.T) {
	var got []RetryNotice
	var fallback atomic.Int32
	ctx := WithRetryNotify(context.Background(), func(n RetryNotice) { got = append(got, n) })
	policy := fastRetry(3)
	policy.Notify = func(RetryNotice) { fallback.Add(1) }
	inner := &flakyModel{fail: []error{overloaded(), overloaded()}, text: "ok"}
	if _, err := (&retried{inner: inner, policy: policy}).Generate(ctx, "s", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Attempt != 1 || got[1].Attempt != 2 || got[1].Max != 3 || got[1].Reason != "HTTP 529" || fallback.Load() != 0 {
		t.Fatalf("notices: %+v (fallback calls=%d)", got, fallback.Load())
	}
	if RetryNotifier(context.Background()) != nil {
		t.Fatal("no notifier without WithRetryNotify")
	}
}

// 等待期间调用方取消:立刻返回,不再多发一次请求。
func TestRetriedWaitIsCancelable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inner := &flakyModel{fail: []error{overloaded(), overloaded()}}
	go func() {
		time.Sleep(5 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	_, err := (&retried{inner: inner, policy: RetryPolicy{Max: 10, baseDelay: time.Hour}}).Generate(ctx, "s", nil, nil, nil)
	if !errors.Is(err, context.Canceled) || inner.calls.Load() != 1 || time.Since(started) > time.Second {
		t.Fatalf("cancel must cut the wait: err=%v calls=%d after %s", err, inner.calls.Load(), time.Since(started))
	}
}

// 服务端要求等待超过上限:不重试,错误里写明。
func TestRetriedHintTooLongSurfaces(t *testing.T) {
	inner := &flakyModel{fail: []error{&StatusError{Status: 529, RetryAfter: 90 * time.Second}}}
	_, err := (&retried{inner: inner, policy: fastRetry(10)}).Generate(context.Background(), "s", nil, nil, nil)
	var se *StatusError
	if !errors.As(err, &se) || !strings.Contains(err.Error(), "不再重试") || !strings.Contains(err.Error(), "1m30s") || inner.calls.Load() != 1 {
		t.Fatalf("got %v (calls=%d)", err, inner.calls.Load())
	}
}

// 流式:还没交出任何事件就失败 → 重开一条流,调用方只看到完整的一条。
func TestRetriedStreamReopensBeforeFirstEvent(t *testing.T) {
	inner := &flakyModel{streams: [][]StreamEvent{
		{{Kind: EventError, Err: overloaded()}},
		{{Kind: EventTextDelta, Text: "hi"}, {Kind: EventDone}},
	}}
	seq, err := (&retried{inner: inner, policy: fastRetry(3)}).GenerateStream(context.Background(), "s", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := collect(t, seq)
	if len(got) != 2 || got[0].Text != "hi" || got[1].Kind != EventDone || inner.opens.Load() != 2 {
		t.Fatalf("caller must see one clean stream: %+v (opens=%d)", got, inner.opens.Load())
	}
}

// 流式:已经有输出之后的失败原样上抛——重放会在界面上留下半截重复内容。
func TestRetriedStreamNeverReplaysAfterOutput(t *testing.T) {
	boom := errors.New("读流失败")
	inner := &flakyModel{streams: [][]StreamEvent{
		{{Kind: EventTextDelta, Text: "半截"}, {Kind: EventError, Err: boom}},
		{{Kind: EventTextDelta, Text: "不该出现"}, {Kind: EventDone}},
	}}
	seq, _ := (&retried{inner: inner, policy: fastRetry(3)}).GenerateStream(context.Background(), "s", nil, nil, nil)
	got := collect(t, seq)
	if len(got) != 2 || got[1].Kind != EventError || got[1].Err != boom || inner.opens.Load() != 1 {
		t.Fatalf("must surface the error without replaying: %+v (opens=%d)", got, inner.opens.Load())
	}
}

// 流式的请求级失败(建连/非 200)在返回前重试完。
func TestRetriedStreamRequestLevelError(t *testing.T) {
	inner := &flakyModel{streams: [][]StreamEvent{
		{{Kind: openFail, Err: overloaded()}},
		{{Kind: EventDone}},
	}}
	seq, err := (&retried{inner: inner, policy: fastRetry(3)}).GenerateStream(context.Background(), "s", nil, nil, nil)
	if err != nil || len(collect(t, seq)) != 1 || inner.opens.Load() != 2 {
		t.Fatalf("request-level failure must be retried: err=%v opens=%d", err, inner.opens.Load())
	}
}

// 两段共用一份计数:请求级失败用掉的次数,流里不能再花。
func TestRetriedStreamSharesTheAttemptBudget(t *testing.T) {
	boom := errors.New("读流失败")
	inner := &flakyModel{streams: [][]StreamEvent{
		{{Kind: openFail, Err: overloaded()}},
		{{Kind: EventError, Err: boom}},
		{{Kind: EventDone}},
	}}
	seq, _ := (&retried{inner: inner, policy: fastRetry(1)}).GenerateStream(context.Background(), "s", nil, nil, nil)
	got := collect(t, seq)
	if len(got) != 1 || got[0].Err != boom || inner.opens.Load() != 2 {
		t.Fatalf("budget is shared: %+v (opens=%d)", got, inner.opens.Load())
	}
}

// ===== 两协议 httptest 集成 =====

const (
	chatOK        = `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":2}}`
	anthropicOK   = `{"id":"msg_t","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","model":"m","usage":{"input_tokens":1,"output_tokens":2}}`
	glmOverloaded = `{"type":"error","error":{"type":"overloaded_error","code":"1305","message":"[1305][该模型当前访问量过大，请您稍后再试]"}}`
)

// flakyServer 前 failures 次回 given 状态与 body,之后回 OK;计数请求次数。
func flakyServer(t *testing.T, failures, status int, body, ok string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if int(hits.Add(1)) <= failures {
			w.WriteHeader(status)
			w.Write([]byte(body))
			return
		}
		w.Write([]byte(ok))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

var hi = []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}

// GLM 中转 529 过载连着来:openai-compat 扛过去,调用方只看到成功。
func TestOpenAICompatRetriesOverloaded(t *testing.T) {
	srv, hits := flakyServer(t, 2, 529, `{"error":{"message":"overloaded","type":"server_error"}}`, chatOK)
	m := &retried{inner: NewOpenAICompat("m", srv.URL, ""), policy: fastRetry(3)}
	res, err := m.Generate(context.Background(), "sys", nil, hi, nil)
	if err != nil || res.Text != "ok" || hits.Load() != 3 {
		t.Fatalf("res=%+v err=%v hits=%d", res, err, hits.Load())
	}
}

func TestAnthropicRetriesOverloaded(t *testing.T) {
	srv, hits := flakyServer(t, 1, 529, glmOverloaded, anthropicOK)
	m := &retried{inner: NewAnthropicWithBaseURL("m", srv.URL), policy: fastRetry(3)}
	res, err := m.Generate(context.Background(), "sys", nil, hi, nil)
	if err != nil || res.Text != "ok" || hits.Load() != 2 {
		t.Fatalf("res=%+v err=%v hits=%d", res, err, hits.Load())
	}
}

// SDK 自带重试已关:裸适配器对 503 只打一次(重不重试由装饰器决定)。
func TestAnthropicSDKRetriesAreOff(t *testing.T) {
	srv, hits := flakyServer(t, 5, 503, `{"type":"error","error":{"type":"api_error","message":"down"}}`, anthropicOK)
	started := time.Now()
	_, err := NewAnthropicWithBaseURL("m", srv.URL).Generate(context.Background(), "sys", nil, hi, nil)
	if err == nil || hits.Load() != 1 || time.Since(started) > 500*time.Millisecond {
		t.Fatalf("bare model must fail after one attempt: err=%v hits=%d after %s", err, hits.Load(), time.Since(started))
	}
}

// 智谱 1308(套餐额度用尽)虽然也是 429,重试无济于事:两协议都只打一次。
func TestQuota429IsNotRetried(t *testing.T) {
	const quota = `{"error":{"code":"1308","message":"该模型调用额度已达上限","type":"rate_limit_error"}}`
	for name, build := range map[string]func(base string) LanguageModel{
		"openai-compat": func(base string) LanguageModel { return NewOpenAICompat("m", base, "") },
		"anthropic":     func(base string) LanguageModel { return NewAnthropicWithBaseURL("m", base) },
	} {
		srv, hits := flakyServer(t, 5, 429, quota, chatOK)
		_, err := (&retried{inner: build(srv.URL), policy: fastRetry(10)}).Generate(context.Background(), "sys", nil, hi, nil)
		if err == nil || hits.Load() != 1 {
			t.Errorf("%s: quota 429 must fail fast: err=%v hits=%d", name, err, hits.Load())
		}
	}
}

// openai-compat 的错误文案逐字节不变(StatusError 的 Error() 就是原来的协议前缀文案)。
func TestStatusErrorKeepsLegacyText(t *testing.T) {
	body := `{"error":{"message":"Incorrect API key provided","type":"invalid_request_error"}}`
	srv, hits := flakyServer(t, 1, 401, body, chatOK)
	_, err := (&retried{inner: NewOpenAICompat("m", srv.URL, ""), policy: fastRetry(10)}).Generate(context.Background(), "sys", nil, hi, nil)
	const want = "openai-compat: HTTP 401: invalid_request_error: Incorrect API key provided"
	if err == nil || err.Error() != want || hits.Load() != 1 {
		t.Fatalf("got %q, want %q (hits=%d)", err, want, hits.Load())
	}
}

// openai-compat 读得到服务端的等待提示,且 x-should-retry 头能压过状态码。
func TestOpenAICompatHonorsServerHeaders(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", "90")
			w.WriteHeader(529)
			w.Write([]byte(`{"error":{"message":"overloaded"}}`))
			return
		}
		w.Write([]byte(chatOK))
	}))
	t.Cleanup(srv.Close)
	_, err := (&retried{inner: NewOpenAICompat("m", srv.URL, ""), policy: fastRetry(10)}).Generate(context.Background(), "sys", nil, hi, nil)
	var se *StatusError
	if !errors.As(err, &se) || se.RetryAfter != 90*time.Second || hits.Load() != 1 || !strings.Contains(err.Error(), "不再重试") {
		t.Fatalf("Retry-After beyond the cap must stop at once: err=%v hits=%d", err, hits.Load())
	}
}

// M1-1：message_start 计费但尚无输出；中断和流内过载都只应把成功那次交给上层。
func TestAnthropicRetryAfterMessageStart(t *testing.T) {
	for _, scenario := range []string{"truncated", "overloaded"} {
		t.Run(scenario, func(t *testing.T) {
			var hits atomic.Int32
			inner, _ := localProtocol(t, "anthropic", func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					events := []sseEvent{{"message_start", `{"type":"message_start","message":{"type":"message","role":"assistant","usage":{"input_tokens":17}}}`}}
					if scenario == "truncated" {
						// 声明较大的正文，正常关闭连接即可稳定复现 unexpected EOF。
						w.Header().Set("Content-Length", "4096")
					} else {
						events = append(events, sseEvent{"error", glmOverloaded})
					}
					writeSSE(w, events)
					return
				}
				writeSSE(w, []sseEvent{
					{"message_start", `{"type":"message_start","message":{"type":"message","role":"assistant","usage":{"input_tokens":23}}}`},
					{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`},
					{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`},
					{"message_stop", `{"type":"message_stop"}`},
				})
			})
			var attempts []UsageRecord
			ctx := WithUsageObserver(context.Background(), func(r UsageRecord) { attempts = append(attempts, r) })
			model := Accounted(&retried{inner: inner, policy: fastRetry(1)}, "main")
			seq, err := model.GenerateStream(ctx, "sys", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := collect(t, seq)
			if hits.Load() != 2 || len(got) != 3 || got[0].Kind != EventTextDelta || got[0].Text != "ok" ||
				got[1].Kind != EventUsage || got[1].Usage.Input != 23 || got[1].Usage.Output != 2 || got[2].Kind != EventDone {
				t.Fatalf("requests=%d events=%+v", hits.Load(), got)
			}
			if len(attempts) != 2 || attempts[0].CallKind != "main" || attempts[0].Outcome != "failed" ||
				attempts[0].Usage.Input != 17 || !attempts[0].Usage.InputKnown ||
				attempts[1].CallKind != "retry" || attempts[1].Outcome != "ok" || attempts[1].Usage != got[1].Usage {
				t.Fatalf("usage=%+v", attempts)
			}
		})
	}
}

func TestRetryUsageBeforeOutputKeepsCommittedAttempt(t *testing.T) {
	for _, kind := range []string{EventTextDelta, EventThinkingDelta, EventThinking, EventToolCall} {
		t.Run(kind, func(t *testing.T) {
			inner := &flakyModel{streams: [][]StreamEvent{
				{{Kind: EventUsage, Usage: Usage{Input: 10}}, {Kind: kind, Text: "first", Call: ToolCall{ID: "a"}}, {Kind: EventError, Err: overloaded()}},
				{{Kind: EventDone}},
			}}
			seq, err := (&retried{inner: inner, policy: fastRetry(1)}).GenerateStream(context.Background(), "", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := collect(t, seq)
			if inner.opens.Load() != 1 || len(got) != 3 || got[0].Usage.Input != 10 || got[1].Kind != kind || got[2].Kind != EventError {
				t.Fatalf("opens=%d events=%+v", inner.opens.Load(), got)
			}
		})
	}
}

func TestRetryUsageOnlyForFinalAttempt(t *testing.T) {
	for _, terminal := range []StreamEvent{{Kind: EventDone}, {Kind: EventError, Err: overloaded()}} {
		t.Run(terminal.Kind, func(t *testing.T) {
			inner := &flakyModel{streams: [][]StreamEvent{
				{{Kind: EventUsage, Usage: Usage{Input: 5}}, {Kind: EventError, Err: overloaded()}},
				{{Kind: EventUsage, Usage: Usage{Input: 11}}, terminal},
			}}
			seq, err := (&retried{inner: inner, policy: fastRetry(1)}).GenerateStream(context.Background(), "", nil, hi, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := collect(t, seq)
			if inner.opens.Load() != 2 || len(got) != 2 || got[0].Kind != EventUsage || got[0].Usage.Input != 11 ||
				got[1].Kind != terminal.Kind || got[1].Err != terminal.Err {
				t.Fatalf("opens=%d events=%+v", inner.opens.Load(), got)
			}
		})
	}
}
