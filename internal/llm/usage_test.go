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

func TestUsageObserverCanceledConsumer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var records []UsageRecord
	ctx = WithUsageObserver(ctx, func(r UsageRecord) { records = append(records, r) })
	ctx = WithUsageObserver(ctx, nil)
	m := Accounted(&flakyModel{streams: [][]StreamEvent{{
		{Kind: EventUsage, Usage: Usage{Input: 17}}, {Kind: EventTextDelta, Text: "part"}, {Kind: EventDone},
	}}}, "main")
	seq, err := m.GenerateStream(ctx, "", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for ev := range seq {
		if ev.Kind == EventTextDelta {
			cancel()
			break
		}
	}
	if len(records) != 1 || records[0].Outcome != "interrupted" || records[0].Usage.Input != 17 {
		t.Fatalf("records=%+v", records)
	}
}
