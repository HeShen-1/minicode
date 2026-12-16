package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

type timedChrome struct {
	liveChrome
	eventsV2 []ToolEvent
	onEvent  func(ToolEvent)
}

func (c *timedChrome) ToolEvent(e ToolEvent) {
	c.eventsV2 = append(c.eventsV2, e)
	if c.onEvent != nil {
		c.onEvent(e)
	}
}

func TestParallelEventsBeforeBarrier(t *testing.T) {
	release := make(chan struct{})
	slowStarted := make(chan struct{})
	chrome := &timedChrome{onEvent: func(e ToolEvent) {
		if e.CallID == "fast" && !e.FinishedAt.IsZero() {
			close(release)
		}
	}}
	raw := strings.Repeat("text\n", 200)
	reg := tools.NewRegistry(tools.Tool{Name: "read", ConcurrencySafe: true, Run: func(ctx context.Context, in map[string]any) (string, bool) {
		if in["wait"] == true {
			close(slowStarted)
			select {
			case <-release:
				return "slow", false
			case <-time.After(2 * time.Second):
				return "completion not emitted until barrier", true
			}
		}
		<-slowStarted
		return tools.Truncate(ctx, raw), false
	}})
	a := Agent{Tools: reg, Chrome: chrome, ParallelTools: true}
	um, _, _ := a.executeTools(t.Context(), []llm.ToolCall{{ID: "slow", Name: "read", Input: map[string]any{"wait": true}}, {ID: "fast", Name: "read"}}, new(bool))
	ev := chrome.eventsV2
	if len(ev) != 4 || ev[2].CallID != "fast" || ev[3].CallID != "slow" || ev[2].FinishedAt.After(ev[3].FinishedAt) {
		t.Fatal(ev)
	}
	for i := 0; i < 2; i++ {
		start, end := ev[i], ev[2]
		if start.CallID == "slow" {
			end = ev[3]
		}
		if !start.FinishedAt.IsZero() || start.StartedAt == nil || end.StartedAt == nil || !start.StartedAt.Equal(*end.StartedAt) || end.DurationMS != end.FinishedAt.Sub(*end.StartedAt).Milliseconds() {
			t.Fatal(ev)
		}
	}
	if len(um.Blocks) != 2 || um.Blocks[0].ID != "slow" || um.Blocks[0].Text != "slow" || um.Blocks[1].ID != "fast" {
		t.Fatal(um)
	}
	if ev[2].RawBytes != int64(len(raw)) || ev[2].TruncatedBytes != int64(len(um.Blocks[1].Text)) || ev[2].TruncatedBytes >= ev[2].RawBytes || ev[2].PreviewBytes >= ev[2].TruncatedBytes {
		t.Fatal(ev[2])
	}
}

func TestCancelDuringPermissionCompletesHistory(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	prompted := false
	g.SetPromptV2(func(pctx context.Context, p permission.PromptRequest) (permission.AskResponse, error) {
		if p.CallID != "ask" {
			t.Fatal(p.CallID)
		}
		prompted = true
		cancel()
		<-pctx.Done()
		return permission.AskResponse{Decision: permission.OutcomeAllowSession}, nil
	})
	called := false
	chrome := &timedChrome{}
	a := Agent{Chrome: chrome, ParallelTools: true, Tools: tools.NewRegistry(tools.NewRunCommand(t.TempDir(), g), tools.Tool{Name: "next", ConcurrencySafe: true, Run: func(context.Context, map[string]any) (string, bool) { called = true; return "", false }})}
	calls := []llm.ToolCall{{ID: "ask", Name: "run_command", Input: map[string]any{"command": "echo x"}}, {ID: "a", Name: "next"}, {ID: "b", Name: "next"}}
	um, _, allErr := a.executeTools(ctx, calls, new(bool))
	if !prompted || called || !allErr || len(um.Blocks) != 3 || len(chrome.eventsV2) != 4 {
		t.Fatal(um, chrome.eventsV2)
	}
	for i, b := range um.Blocks {
		e := chrome.eventsV2[i+1]
		if b.ID != calls[i].ID || !b.IsError || !strings.Contains(b.Text, "取消") || !e.Interrupted || e.CallID != b.ID || e.FinishedAt.IsZero() || (i > 0 && e.StartedAt != nil) {
			t.Fatal(b, e)
		}
	}
}
