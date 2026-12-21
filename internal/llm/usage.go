package llm

import (
	"context"
	"errors"
	"io"
	"iter"
)

// UsageRecord 对应一次尝试。Usage 的 Known 字段为 false 时不应推断零费用。
type UsageRecord struct {
	CallKind string // main、compact、continuation 或 retry
	Outcome  string // ok、failed 或 interrupted
	Usage    Usage
}

type usageObserverKey struct{}
type retryAttemptKey struct{}
type callKindKey struct{}

// CallKindFromContext 返回外层 Accounted 包装附着的调用类别（如 main/compact/retry/continuation），
// 供 subagentModel 识别子代理内的压缩、超窗重试与截断续写，而不破坏单次记账语义。
func CallKindFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	kind, _ := ctx.Value(callKindKey{}).(string)
	return kind
}

// WithUsageObserver 订阅 Accounted 模型的逐次用量。允许宿主审计和本轮累计同时订阅。
func WithUsageObserver(ctx context.Context, fn func(UsageRecord)) context.Context {
	if fn == nil {
		return ctx
	}
	if previous, _ := ctx.Value(usageObserverKey{}).(func(UsageRecord)); previous != nil {
		return context.WithValue(ctx, usageObserverKey{}, func(r UsageRecord) { previous(r); fn(r) })
	}
	return context.WithValue(ctx, usageObserverKey{}, fn)
}

type accounted struct {
	LanguageModel
	kind string
}

// Accounted 在重试装饰器内层记账，避免把最终成功的响应再统计一遍。
// 只装饰本次调用，不修改多个子代理可能共享的模型。
func Accounted(model LanguageModel, kind string) LanguageModel {
	if r, ok := model.(*retried); ok {
		copy := *r
		copy.inner = accounted{r.inner, kind}
		return &copy
	}
	return accounted{model, kind}
}

func (a accounted) report(ctx context.Context, u Usage, err error) {
	fn, _ := ctx.Value(usageObserverKey{}).(func(UsageRecord))
	if fn == nil {
		return
	}
	kind := a.kind
	if ctx.Value(retryAttemptKey{}) == true {
		kind = "retry"
	}
	outcome := "ok"
	if err != nil {
		outcome = "failed"
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			outcome = "interrupted"
		}
	}
	fn(UsageRecord{CallKind: kind, Outcome: outcome, Usage: u})
}

func (a accounted) Generate(ctx context.Context, system string, tools []ToolInfo, msgs []Message, opts map[string]any) (Result, error) {
	ctx = context.WithValue(ctx, callKindKey{}, a.kind)
	r, err := a.LanguageModel.Generate(ctx, system, tools, msgs, opts)
	a.report(ctx, r.Usage, err)
	return r, err
}

func (a accounted) GenerateStream(ctx context.Context, system string, tools []ToolInfo, msgs []Message, opts map[string]any) (iter.Seq[StreamEvent], error) {
	ctx = context.WithValue(ctx, callKindKey{}, a.kind)
	seq, err := a.LanguageModel.GenerateStream(ctx, system, tools, msgs, opts)
	if err != nil {
		a.report(ctx, Usage{}, err)
		return nil, err
	}
	return func(yield func(StreamEvent) bool) {
		var u Usage
		var terminal error = io.ErrUnexpectedEOF
		defer func() { a.report(ctx, u, terminal) }()
		for ev := range seq {
			switch ev.Kind {
			case EventUsage:
				u = ev.Usage
			case EventDone:
				terminal = nil
			case EventError:
				terminal = ev.Err
			}
			if !yield(ev) {
				if terminal == io.ErrUnexpectedEOF && ctx.Err() != nil {
					terminal = ctx.Err()
				}
				return
			}
		}
	}, nil
}
