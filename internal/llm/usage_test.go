package llm

import (
	"context"
	"reflect"
	"testing"
)

func TestUsageObserverPhysicalAttempts(t *testing.T) {
	var got []UsageRecord
	ctx := WithUsageObserver(context.Background(), func(r UsageRecord) { got = append(got, r) })
	inner := &flakyModel{fail: []error{overloaded()}, streams: [][]StreamEvent{
		{{Kind: openFail, Err: overloaded()}},
		{{Kind: EventError, Err: overloaded()}},
		{{Kind: EventUsage, Usage: Usage{Input: 42, Output: 1}}, {Kind: EventUsage, Usage: Usage{Input: 42, Output: 3}}, {Kind: EventError, Err: context.Canceled}},
	}}
	m := Accounted(&retried{inner: inner, policy: fastRetry(2)}, "main")
	if _, err := m.Generate(ctx, "", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	seq, err := m.GenerateStream(ctx, "", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	collect(t, seq)
	want := []UsageRecord{
		{CallKind: "main", Outcome: "failed"},
		{CallKind: "retry", Outcome: "ok"},
		{CallKind: "main", Outcome: "failed"},
		{CallKind: "retry", Outcome: "failed"},
		{CallKind: "retry", Outcome: "interrupted", Usage: Usage{Input: 42, Output: 3}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("attempts=%+v", got)
	}
}
