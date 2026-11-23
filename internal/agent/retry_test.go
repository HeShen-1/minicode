package agent

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// retryingModel 模拟 llm 层的重试:从 ctx 上取通知口,报一次 529 后正常回答。
type retryingModel struct{ scriptModel }

func (m *retryingModel) Generate(ctx context.Context, system string, infos []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (llm.Result, error) {
	if fn := llm.RetryNotifier(ctx); fn != nil {
		fn(llm.RetryNotice{Attempt: 2, Max: 10, Delay: 2900 * time.Millisecond, Reason: "HTTP 529"})
	}
	return m.scriptModel.Generate(ctx, system, infos, msgs, opts)
}

// retryChrome 实现了 RetrySink 的渲染器:记下通知;其余进度行是 no-op。
type retryChrome struct{ got []llm.RetryNotice }

func (c *retryChrome) ToolCalled(string, map[string]any, string, bool, time.Duration) {}
func (c *retryChrome) TurnStats(int, int, int, int)                                   {}
func (c *retryChrome) Retrying(n llm.RetryNotice)                                     { c.got = append(c.got, n) }

// 通知口挂在 ctx 上:模型层在这次调用里报的重试,agent 能收到。
func TestRunReportsRetryAsPlainText(t *testing.T) {
	var out bytes.Buffer
	ag := &Agent{
		Model: &retryingModel{scriptModel{results: []llm.Result{{Text: "答"}}}},
		Tools: tools.NewRegistry(),
		Out:   &out,
	}
	if res := ag.Run(context.Background(), &[]llm.Message{}); res.Answer != "答" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if want := "  [retry] HTTP 529,3s 后重试 2/10\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("plain path must print %q, got %q", want, out.String())
	}
}

// 渲染器实现了 RetrySink:交给主题,不再往 Out 写纯文本。
func TestRunHandsRetryToChrome(t *testing.T) {
	var out bytes.Buffer
	ch := &retryChrome{}
	ag := &Agent{
		Model:  &retryingModel{scriptModel{results: []llm.Result{{Text: "答"}}}},
		Tools:  tools.NewRegistry(),
		Out:    &out,
		Chrome: ch,
	}
	if res := ag.Run(context.Background(), &[]llm.Message{}); res.Answer != "答" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(ch.got) != 1 || ch.got[0].Attempt != 2 || ch.got[0].Reason != "HTTP 529" {
		t.Fatalf("chrome must get the notice: %+v", ch.got)
	}
	if strings.Contains(out.String(), "[retry]") {
		t.Fatalf("themed path must not print the plain line, got %q", out.String())
	}
}
