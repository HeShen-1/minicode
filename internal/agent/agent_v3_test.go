package agent

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// liveChrome 实现可选扩展:开始/完整输出/完成三件事都要按序到达。
type liveChrome struct {
	events []string
	out    string
}

func (c *liveChrome) ToolStarted(name string, _ map[string]any) {
	c.events = append(c.events, "start:"+name)
}
func (c *liveChrome) ToolOutput(name, output string) {
	c.events = append(c.events, "output:"+name)
	c.out = output
}
func (c *liveChrome) ToolCalled(name string, _ map[string]any, _ string, _ bool, _ time.Duration) {
	c.events = append(c.events, "called:"+name)
}
func (c *liveChrome) TurnStats(int, int, int, int) {}

func TestChromeLiveExtensionsReceiveFullOutput(t *testing.T) {
	long := ""
	for i := 0; i < 80; i++ {
		long += "x"
	}
	reg := tools.NewRegistry(tools.Tool{
		Name: "big", Description: "大输出",
		Run: func(context.Context, map[string]any) (string, bool) { return long, false },
	})
	chrome := &liveChrome{}
	ag := &Agent{
		Model: &scriptModel{results: []llm.Result{
			{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "big", Input: map[string]any{}}}},
			{Text: "done"},
		}},
		Tools: reg, Out: io.Discard, Chrome: chrome,
	}
	ag.Run(context.Background(), &[]llm.Message{})

	want := []string{"start:big", "output:big", "called:big"}
	if len(chrome.events) != len(want) {
		t.Fatalf("events = %v", chrome.events)
	}
	for i := range want {
		if chrome.events[i] != want[i] {
			t.Fatalf("events = %v, want %v", chrome.events, want)
		}
	}
	if chrome.out != long {
		t.Fatalf("ToolOutput 应拿完整输出(len=%d), got len=%d", len(long), len(chrome.out))
	}
}
