package agent

import (
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// 首次超窗，第二次是摘要，第三次重试被截断，第四次续写。
type usageScript struct {
	scriptModel
	calls int
}

func (m *usageScript) Generate(ctx context.Context, system string, infos []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (llm.Result, error) {
	m.calls++
	if m.calls == 1 {
		return llm.Result{}, &llm.StatusError{Status: 400, Body: "prompt is too long"}
	}
	return m.scriptModel.Generate(ctx, system, infos, msgs, opts)
}

func TestUsageIncludesCompactionRetryAndContinuation(t *testing.T) {
	m := &usageScript{scriptModel: scriptModel{results: []llm.Result{
		{Text: "summary", Usage: llm.Usage{Input: 100, Output: 7, CacheRead: 80}},
		{Text: "a", StopReason: "length", Usage: llm.Usage{Input: 50, Output: 10}},
		{Text: "b", Usage: llm.Usage{Input: 80, Output: 2}},
	}}}
	msgs := []llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: strings.Repeat("old", 200)}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "ok"}}},
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "new"}}},
	}
	var got []string
	ctx := llm.WithUsageObserver(context.Background(), func(r llm.UsageRecord) { got = append(got, r.CallKind+"/"+r.Outcome) })
	ag := Agent{Model: m, Tools: tools.NewRegistry(), Out: io.Discard, TurnCompactor: history.NewTurnCompactor(nil)}
	res := ag.Run(ctx, &msgs)
	if !reflect.DeepEqual(got, []string{"main/failed", "compact/ok", "retry/ok", "continuation/ok"}) || m.calls != 4 || !res.Compacted || res.Failed || res.Answer != "ab" || res.TokensIn != 230 || res.TokensOut != 19 || res.LastUsage.Input != 80 {
		t.Fatalf("attempts=%v result=%+v", got, res)
	}
}

func TestOverflowWithoutSafeCutStops(t *testing.T) {
	for _, msgs := range [][]llm.Message{
		{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: strings.Repeat("first", 20000)}}}},
		{{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockToolCall, ID: "id"}}},
			{Role: "user", Blocks: []llm.Block{{Type: llm.BlockToolResult, ID: "id", Text: strings.Repeat("result", 20000)}}}},
	} {
		m := &usageScript{}
		ag := Agent{Model: m, Tools: tools.NewRegistry(), Out: io.Discard, TurnCompactor: history.NewTurnCompactor(nil)}
		var audit history.CompactionRecord
		ctx := history.WithCompactionObserver(context.Background(), func(r history.CompactionRecord) { audit = r })
		res := ag.Run(ctx, &msgs)
		if m.calls != 1 || !res.Failed || res.Compacted || audit.Fallback != "no_safe_boundary" || audit.Replaced != nil || history.ValidateToolPairs(msgs) != nil {
			t.Fatalf("calls=%d result=%+v audit=%+v", m.calls, res, audit)
		}
	}
}
