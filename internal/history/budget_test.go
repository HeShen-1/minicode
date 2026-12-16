package history

import (
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

func TestContextBudgetReserveFloor(t *testing.T) {
	for _, tc := range []struct{ window, reserve, want int }{
		{0, 8192, 3277}, {0, 16384, 3277}, {4096, 8192, 1638}, {8192, 512, 6041},
	} {
		b := ContextBudget{WindowTokens: tc.window, OutputReserve: tc.reserve}
		var r CompactionRecord
		ctx := WithCompactionObserver(WithContextBudget(context.Background(), b), func(record CompactionRecord) { r = record })
		m := &summaryModel{fakeModel: fakeModel{text: "short"}}
		msgs := []llm.Message{
			{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: strings.Repeat("old", 500)}}},
			{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "new"}}},
		}
		MaybeCompact(ctx, m, &msgs, io.Discard, nil)
		if r.ThresholdTokens != tc.want || r.Fallback != "below_threshold" || m.calls != 0 {
			t.Errorf("window=%d reserve=%d threshold=%d want=%d calls=%d", tc.window, tc.reserve, r.ThresholdTokens, tc.want, m.calls)
		}
	}
}

func TestCompactionObserverChainsAndSkipsNil(t *testing.T) {
	var got []string
	ctx := WithCompactionObserver(context.Background(), func(r CompactionRecord) { got = append(got, "host/"+r.Fallback) })
	ctx = WithCompactionObserver(ctx, func(r CompactionRecord) { got = append(got, "local/"+r.Fallback) })
	ctx = WithCompactionObserver(ctx, nil)
	var msgs []llm.Message
	MaybeCompact(ctx, fakeModel{}, &msgs, io.Discard, nil)
	if !reflect.DeepEqual(got, []string{"host/below_threshold", "local/below_threshold"}) {
		t.Fatalf("observers=%v", got)
	}
}
