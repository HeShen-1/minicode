package history

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

func TestForcedCompactionNeverOrphansToolResult(t *testing.T) {
	for _, msgs := range [][]llm.Message{turnPair("only", 30000), turnHistory(1), turnHistory(2)} {
		original := append([]llm.Message(nil), msgs...)
		model := &summaryModel{fakeModel: fakeModel{text: "ok"}}
		ok := NewTurnCompactor(nil).CompactAtTurnStartWithUsage(context.Background(), model, &msgs, io.Discard, 0, true)
		if err := ValidateToolPairs(msgs); err != nil {
			t.Fatal(err)
		}
		if len(original) <= 3 {
			if ok || model.calls != 0 || !reflect.DeepEqual(msgs, original) {
				t.Fatalf("indivisible group or unusable prefix, len=%d calls=%d", len(msgs), model.calls)
			}
		} else if !ok || !reflect.DeepEqual(msgs[2:], original[3:]) {
			t.Fatalf("must retain final group intact, len=%d", len(msgs))
		}
	}
}

func TestValidateToolPairsParallelCalls(t *testing.T) {
	call := func(id string) llm.Block { return llm.Block{Type: llm.BlockToolCall, ID: id} }
	result := func(id string) llm.Block { return llm.Block{Type: llm.BlockToolResult, ID: id} }
	a := llm.Message{Role: "assistant", Blocks: []llm.Block{call("a"), call("b")}}
	u := llm.Message{Role: "user", Blocks: []llm.Block{result("b"), result("a"), {Type: llm.BlockText, Text: "steer"}}}
	if err := ValidateToolPairs([]llm.Message{a, u}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]llm.Message{
		{u}, {a}, {a, {Role: "user"}, u}, {a, {Role: "user", Blocks: []llm.Block{result("a")}}},
		{a, {Role: "user", Blocks: []llm.Block{result("a"), result("a")}}},
		{{Role: "assistant", Blocks: []llm.Block{call("a"), call("a")}}, u},
		{{Role: "user", Blocks: []llm.Block{call("b"), call("a")}}, u},
		{{Role: "assistant", Blocks: []llm.Block{call("")}}, {Role: "user", Blocks: []llm.Block{result("")}}},
	} {
		if ValidateToolPairs(bad) == nil {
			t.Fatalf("accepted invalid group: %+v", bad)
		}
		sink := &fakeSink{}
		CompactNow(context.Background(), fakeModel{text: "ok"}, &bad, io.Discard, sink)
		if sink.calls != 0 {
			t.Fatal("invalid history persisted")
		}
	}
}

type summaryModel struct {
	fakeModel
	usage llm.Usage
	calls int
}

func (m *summaryModel) Generate(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (llm.Result, error) {
	m.calls++
	r := llm.Result{Text: m.text, Usage: m.usage}
	if m.fail {
		return r, errors.New("failed")
	}
	return r, nil
}

func TestCompactionUsageAndAtomicRollback(t *testing.T) {
	for _, tc := range []struct {
		status, text string
		fail         bool
	}{
		{"ok", "short", false}, {"empty", " \n ", false}, {"failed", "partial", true}, {"not_shorter", strings.Repeat("x", 100000), false},
	} {
		t.Run(tc.status, func(t *testing.T) {
			msgs := turnHistory(5)
			sink := &fakeSink{}
			model := &summaryModel{fakeModel: fakeModel{text: tc.text, fail: tc.fail}, usage: llm.Usage{Input: 61, Output: 2, CacheRead: 50}}
			var records []llm.UsageRecord
			var audit CompactionRecord
			ctx := llm.WithUsageObserver(context.Background(), func(r llm.UsageRecord) { records = append(records, r) })
			ctx = WithCompactionObserver(ctx, func(r CompactionRecord) { audit = r })
			ok := NewTurnCompactor(sink).CompactAtTurnStart(ctx, model, &msgs, io.Discard)
			if model.calls != 1 || len(records) != 1 || records[0].CallKind != "compact" || records[0].Usage != model.usage ||
				(records[0].Outcome == "failed") != tc.fail || audit.SummaryUsage != model.usage || audit.SummaryStatus != tc.status {
				t.Fatalf("usage=%+v audit=%+v", records, audit)
			}
			if tc.status == "ok" {
				if !ok || sink.calls != 1 || audit.Replaced == nil || *audit.Replaced != (MessageRange{To: 7}) ||
					audit.TokensAfter >= audit.TokensBefore || !reflect.DeepEqual(audit.PreservedToolCallGroups, [][]string{{"d"}, {"e"}}) || ValidateToolPairs(msgs) != nil {
					t.Fatalf("bad replacement: %+v", audit)
				}
			} else if ok || audit.Replaced != nil || audit.Fallback == "" || audit.TokensBefore != audit.TokensAfter ||
				!reflect.DeepEqual(msgs, turnHistory(5)) || sink.calls != 0 {
				t.Fatalf("partial write on failure: %+v", audit)
			}
		})
	}
}

func TestContextBudgetSharedAcrossBoundaries(t *testing.T) {
	measured := 7000
	for _, tc := range []struct {
		name   string
		budget ContextBudget
		want   bool
	}{
		{"large-window", ContextBudget{WindowTokens: 100000}, false},
		{"exact-threshold", ContextBudget{WindowTokens: 10000, TriggerRatio: .75, OutputReserve: 500, MeasuredTokens: &measured}, true},
		{"measured-below", ContextBudget{WindowTokens: 10000, MeasuredTokens: &measured}, false},
		{"unknown", ContextBudget{}, true},
		{"system", ContextBudget{WindowTokens: 100000, System: strings.Repeat("a", 240000)}, true},
		{"schema", ContextBudget{WindowTokens: 100000, Tools: []llm.ToolInfo{{Description: strings.Repeat("a", 240000)}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, turn := range []bool{false, true} {
				var r CompactionRecord
				ctx := WithCompactionObserver(WithContextBudget(context.Background(), tc.budget), func(record CompactionRecord) { r = record })
				m := &summaryModel{fakeModel: fakeModel{text: "ok"}}
				msgs := turnHistory(5)
				if turn {
					MaybeCompactTurn(ctx, m, &msgs, io.Discard, nil)
				} else {
					msgs = append(msgs, llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "next"}}})
					MaybeCompact(ctx, m, &msgs, io.Discard, nil)
				}
				if (m.calls == 1) != tc.want || (r.Replaced != nil) != tc.want || r.ThresholdTokens <= 0 || (r.TokenCountSource == "measured") != (tc.budget.MeasuredTokens != nil) {
					t.Fatalf("turn=%v record=%+v calls=%d", turn, r, m.calls)
				}
				if tc.name == "exact-threshold" && (r.ThresholdTokens != 7000 || r.TokensBefore != 7000) {
					t.Fatalf("budget: %+v", r)
				}
			}
		})
	}
}
