// retry.go — 模型调用重试的可见性(#63)。重试本身在 llm 层(retry.go 的装饰器),
// loop 看到的只是「这次调用花得久一点」;agent 只负责两件事:把通知口挂到
// ctx 上、让用户看见「在等模型恢复」而不是以为卡死。
package agent

import (
	"context"
	"fmt"

	"github.com/HeShen-1/minicode/internal/llm"
)

// retryContext 给这次 run 的模型调用挂上重试通知。模型实例会被并发的子代理
// 共用,通知不能存在模型里;挂在 ctx 上,属于「这一次调用」。
func (a *Agent) retryContext(ctx context.Context) context.Context {
	return llm.WithRetryNotify(ctx, a.noteRetry)
}

// noteRetry 每次重试前被调用:渲染器实现了 RetrySink 就交给主题,否则落一行
// 纯文本(评测的 Out 是 io.Discard,天然静默)。
func (a *Agent) noteRetry(n llm.RetryNotice) {
	if rs, ok := a.Chrome.(RetrySink); ok {
		rs.Retrying(n)
		return
	}
	fmt.Fprintf(a.Out, "  [retry] %s\n", n)
}
