package runner

import (
	"context"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

type runnerModel struct {
	stream  func(context.Context, []llm.Message) []llm.StreamEvent
	summary string
}

func (m runnerModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	return llm.Result{Text: m.summary, Usage: llm.Usage{Input: 24, Output: 3, InputKnown: true, OutputKnown: true}}, nil
}

func (m runnerModel) GenerateStream(ctx context.Context, _ string, _ []llm.ToolInfo, msgs []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return func(yield func(llm.StreamEvent) bool) {
		for _, event := range m.stream(ctx, msgs) {
			if !yield(event) {
				return
			}
		}
	}, nil
}

func TestRunnerPermissionDenial(t *testing.T) {
	for _, tc := range []struct {
		name        string
		interactive bool
		outcome     TurnOutcome
		modelCalls  int
	}{
		{"print stops", false, TurnPermissionDenied, 1},
		{"interactive continues", true, TurnOK, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const callID = "denied-command"
			const answer = "I can continue without running the command."
			base := t.TempDir()
			modelCalls, prompts := 0, 0
			model := runnerModel{stream: func(_ context.Context, msgs []llm.Message) []llm.StreamEvent {
				modelCalls++
				if modelCalls == 1 {
					return []llm.StreamEvent{
						{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: callID, Name: "run_command", Input: map[string]any{"command": "touch unwanted"}}},
						{Kind: llm.EventDone, StopReason: "tool_calls"},
					}
				}
				last := msgs[len(msgs)-1]
				if last.Role != "user" || len(last.Blocks) != 1 || last.Blocks[0].Type != llm.BlockToolResult ||
					last.Blocks[0].ID != callID || !strings.Contains(last.Blocks[0].Text, "拒绝") {
					t.Fatalf("model did not receive the denial for %s: %+v", callID, last)
				}
				return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: answer}, {Kind: llm.EventDone, StopReason: "stop"}}
			}}
			var prompt PromptFunc
			if tc.interactive {
				prompt = func(_ context.Context, req permission.PromptRequest) (permission.AskResponse, error) {
					prompts++
					if req.CallID != callID {
						t.Errorf("prompt call ID = %q, want %q", req.CallID, callID)
					}
					return permission.AskResponse{Decision: permission.OutcomeDeny}, nil
				}
			}
			rec := sessions.New(t.TempDir())
			defer rec.Close()
			engine := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault}, model, rec)
			var deniedCall string
			result := engine.RunTurn(context.Background(), TurnRequest{Prompt: "try the command"}, prompt, func(e Event) {
				if e.Kind == EventToolFinish && e.Tool.Status == sessions.ToolDenied {
					deniedCall = e.Tool.CallID
				}
			})
			if result.Outcome != tc.outcome || modelCalls != tc.modelCalls || deniedCall != callID {
				t.Fatalf("result=%+v model calls=%d denied call=%q", result, modelCalls, deniedCall)
			}
			if tc.interactive {
				if prompts != 1 || result.Err != nil || result.Answer != answer {
					t.Fatalf("interactive turn did not complete normally: prompts=%d result=%+v", prompts, result)
				}
			} else if result.Err == nil || result.Answer != "" {
				t.Fatalf("print did not report permission denial: %+v", result)
			}
			if _, err := os.Stat(filepath.Join(base, "unwanted")); !os.IsNotExist(err) {
				t.Fatalf("denied tool changed the workspace: %v", err)
			}
		})
	}
}

func TestRunnerSynchronousPromptAndCancellation(t *testing.T) {
	base := t.TempDir()
	model := runnerModel{stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
		return []llm.StreamEvent{
			{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "cancelled", Name: "run_command", Input: map[string]any{"command": "touch unwanted"}}},
			{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "never-dispatched", Name: "write_file", Input: map[string]any{"path": "unwanted", "content": "x"}}},
			{Kind: llm.EventDone, StopReason: "tool_calls"},
		}
	}}
	rec := sessions.New(t.TempDir())
	defer rec.Close()
	engine := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault}, model, rec)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	asked := make(chan permission.PromptRequest, 1)
	go func() {
		select {
		case req := <-asked:
			if req.CallID != "cancelled" || req.SessionID == "" || req.GateID == "" {
				t.Errorf("prompt wasn't bound to the call: %+v", req)
			}
			cancel()
		case <-ctx.Done():
		}
	}()
	var eventKinds []EventKind
	var toolEvents []ToolEvent
	var terminal TurnResult
	result := engine.RunTurn(ctx, TurnRequest{Prompt: "try the command"}, func(ctx context.Context, req permission.PromptRequest) (permission.AskResponse, error) {
		asked <- req
		<-ctx.Done()
		// Even if a frontend selected Allow concurrently with cancellation, there is no dispatch.
		return permission.AskResponse{Decision: permission.OutcomeAllowOnce}, nil
	}, func(e Event) {
		eventKinds = append(eventKinds, e.Kind)
		if e.Tool != nil {
			toolEvents = append(toolEvents, *e.Tool)
		}
		if e.Result != nil {
			terminal = *e.Result
		}
	})
	if result.Outcome != TurnInterrupted || !reflect.DeepEqual(result, terminal) ||
		eventKinds[len(eventKinds)-1] != EventTurnInterrupted {
		t.Fatalf("unmatched terminal event: result=%+v terminal=%+v events=%v", result, terminal, eventKinds)
	}
	if len(toolEvents) != 3 || toolEvents[0].CallID != "cancelled" || toolEvents[1].Status != sessions.ToolInterrupted ||
		toolEvents[2].CallID != "never-dispatched" || toolEvents[2].Status != sessions.ToolInterrupted {
		t.Fatalf("missing or unordered tool terminals: %+v", toolEvents)
	}
	if _, err := os.Stat(filepath.Join(base, "unwanted")); !os.IsNotExist(err) {
		t.Fatalf("cancelled tool changed the workspace: %v", err)
	}
}

func TestRunnerCompactionAuditsReplaceAndFallback(t *testing.T) {
	for _, summary := range []string{"retained summary", ""} {
		t.Run("summary_"+summary, func(t *testing.T) {
			var sent []llm.Message
			model := runnerModel{summary: summary, stream: func(_ context.Context, msgs []llm.Message) []llm.StreamEvent {
				sent = append([]llm.Message(nil), msgs...)
				return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "answer"}, {Kind: llm.EventDone, StopReason: "stop"}}
			}}
			rec := sessions.New(t.TempDir())
			defer rec.Close()
			engine := New(config.RuntimeConfig{Base: t.TempDir(), Mode: permission.ModeDefault,
				Agent: config.AgentSpec{TurnCompaction: true}}, model, rec)
			old := strings.Repeat("old history ", 2300)
			first := engine.RunTurn(context.Background(), TurnRequest{Prompt: old}, nil, nil)
			second := engine.RunTurn(context.Background(), TurnRequest{SessionID: first.SessionID, Prompt: "next question"}, nil, nil)
			if first.Outcome != TurnOK || second.Outcome != TurnOK || second.Usage.Input != 24 {
				t.Fatalf("expected observed compaction usage in second result: %+v %+v", first, second)
			}
			f, err := os.Open(rec.Path())
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			report, err := sessions.ReadAudit(f, second.SessionID, 2)
			if err != nil || len(report.Compactions) != 1 || len(report.Usage) != 2 {
				t.Fatalf("missing compact audit or usage: %+v, %v", report, err)
			}
			event := report.Compactions[0]
			if event.TokenCountSource != sessions.TokensEstimated || event.TokensBefore < event.ThresholdTokens ||
				event.ModelTurn != 0 || report.Usage[0].CallKind != sessions.UsageCompact {
				t.Fatalf("incorrect compact evidence: %+v %+v", event, report.Usage[0])
			}
			if summary == "" {
				if event.Replaced != nil || event.Fallback != "keep_original" || sent[0].Blocks[0].Text != old {
					t.Fatalf("empty summary unexpectedly replaced history: %+v", event)
				}
			} else if event.Replaced == nil || event.Replaced.From != 0 || event.Replaced.To != 2 ||
				event.TokensAfter >= event.TokensBefore || !strings.Contains(sent[0].Blocks[0].Text, summary) {
				t.Fatalf("successful summary did not replace the expected range: %+v", event)
			}
		})
	}
}

func TestRunnerCancelledAtEntryStillEmitsTerminal(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	var events []Event
	result := New(config.RuntimeConfig{}, nil, nil).RunTurn(ctx, TurnRequest{Prompt: "unused"}, nil, func(event Event) {
		events = append(events, event)
	})
	if result.Outcome != TurnBudgetExceeded || len(events) != 1 || events[0].Kind != EventTurnFailed ||
		!reflect.DeepEqual(result, *events[0].Result) {
		t.Fatalf("unexpected terminal for pre-cancelled turn: %+v %+v", result, events)
	}
}

func TestRunnerThinkingStreamOrderingAndAnswerIsolation(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "note.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	modelCalls := 0
	model := runnerModel{stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
		modelCalls++
		if modelCalls == 1 {
			return []llm.StreamEvent{
				{Kind: llm.EventThinkingDelta, Text: "step 1: "},
				{Kind: llm.EventThinkingDelta, Text: "inspect note.txt"},
				{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "read-1", Name: "read_file", Input: map[string]any{"path": "note.txt"}}},
				{Kind: llm.EventDone, StopReason: "tool_calls"},
			}
		}
		return []llm.StreamEvent{
			{Kind: llm.EventThinkingDelta, Text: "step 2: "},
			{Kind: llm.EventThinkingDelta, Text: "summarize"},
			{Kind: llm.EventTextDelta, Text: "final answer"},
			{Kind: llm.EventDone, StopReason: "stop"},
		}
	}}
	rec := sessions.New(t.TempDir())
	defer rec.Close()
	engine := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault}, model, rec)

	var events []Event
	result := engine.RunTurn(context.Background(), TurnRequest{Prompt: "read note"}, nil, func(e Event) {
		events = append(events, e)
	})
	if result.Outcome != TurnOK || result.Answer != "final answer" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if strings.Contains(result.Answer, "step 1") || strings.Contains(result.Answer, "step 2") {
		t.Fatalf("TurnResult.Answer leaked thinking text: %q", result.Answer)
	}

	var kinds []EventKind
	var finalized []Event
	for _, ev := range events {
		switch ev.Kind {
		case EventThinkingDelta, EventThinkingFinalized, EventTextDelta, EventTextFinalized, EventToolStart:
			kinds = append(kinds, ev.Kind)
			if ev.Kind == EventThinkingFinalized {
				finalized = append(finalized, ev)
			}
		}
	}
	wantKinds := []EventKind{
		EventThinkingDelta, EventThinkingDelta, EventThinkingFinalized, EventToolStart,
		EventThinkingDelta, EventThinkingDelta, EventThinkingFinalized, EventTextDelta, EventTextFinalized,
	}
	if !reflect.DeepEqual(kinds, wantKinds) {
		t.Fatalf("thinking/text/tool event order = %v, want %v", kinds, wantKinds)
	}
	if len(finalized) != 2 {
		t.Fatalf("expected 2 EventThinkingFinalized events, got %d", len(finalized))
	}
	if finalized[0].Text != "step 1: inspect note.txt" || finalized[0].DurationMS < 0 {
		t.Fatalf("turn 1 finalized thinking = %+v", finalized[0])
	}
	if finalized[1].Text != "step 2: summarize" || finalized[1].DurationMS < 0 {
		t.Fatalf("turn 2 finalized thinking = %+v", finalized[1])
	}
	if finalized[0].BlockID == finalized[1].BlockID {
		t.Fatalf("expected distinct BlockIDs across model turns, both were %q", finalized[0].BlockID)
	}

	// Interrupted mid-thinking must NOT emit EventThinkingFinalized.
	ctx, cancel := context.WithCancel(context.Background())
	interruptModel := runnerModel{stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
		cancel()
		return []llm.StreamEvent{
			{Kind: llm.EventThinkingDelta, Text: "partial thought"},
			{Kind: llm.EventError, Err: context.Canceled},
		}
	}}
	engine2 := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault}, interruptModel, rec)
	var intEvents []Event
	res2 := engine2.RunTurn(ctx, TurnRequest{Prompt: "interrupt"}, nil, func(e Event) {
		intEvents = append(intEvents, e)
	})
	if res2.Outcome != TurnInterrupted {
		t.Fatalf("expected TurnInterrupted, got %+v", res2)
	}
	for _, ev := range intEvents {
		if ev.Kind == EventThinkingFinalized {
			t.Fatalf("interrupted thinking must not emit EventThinkingFinalized: %+v", ev)
		}
	}

	// Regression (P1-2): even if buffered TextDelta + Done follow ThinkingDelta after ctx cancellation,
	// flushThinking must NOT emit EventThinkingFinalized.
	ctx2, cancel2 := context.WithCancel(context.Background())
	bufferedAfterCancelModel := runnerModel{stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
		cancel2()
		return []llm.StreamEvent{
			{Kind: llm.EventThinkingDelta, Text: "buffered thought"},
			{Kind: llm.EventTextDelta, Text: "buffered text"},
			{Kind: llm.EventDone, StopReason: "stop"},
		}
	}}
	engine3 := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault}, bufferedAfterCancelModel, rec)
	var postCancelEvents []Event
	res3 := engine3.RunTurn(ctx2, TurnRequest{Prompt: "cancel mid-stream"}, nil, func(e Event) {
		postCancelEvents = append(postCancelEvents, e)
	})
	if res3.Outcome != TurnInterrupted {
		t.Fatalf("expected TurnInterrupted, got %+v", res3)
	}
	for _, ev := range postCancelEvents {
		if ev.Kind == EventThinkingFinalized {
			t.Fatalf("post-cancel buffered stream must not emit EventThinkingFinalized: %+v", ev)
		}
	}
}

func TestRunnerWebFetchOptInAndPreview(t *testing.T) {
	base := t.TempDir()
	global := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("MINICODE_CONFIG", global)
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(t.TempDir(), "trust.json"))
	t.Setenv("ANTHROPIC_BASE_URL", "")
	rec := sessions.New(t.TempDir())
	defer rec.Close()
	cfg, err := config.LoadRuntime(base, config.RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	tr := &turn{engine: New(cfg, runnerModel{}, rec)}
	command := tools.NewCommandRunner()
	defer command.Background().KillAll()
	if names := tr.registry(command).Names(); len(names) != 9 || strings.Contains(strings.Join(names, " "), "web_fetch") {
		t.Fatal(names)
	}
	if err := os.WriteFile(global, []byte("[web_fetch]\nenabled=true\ndeny_hosts=['docs.test']\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.LoadRuntime(base, config.RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	const raw = "https://docs.test/guide?token=SECRET#SECRET"
	model := runnerModel{stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
		return []llm.StreamEvent{{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "web", Name: "web_fetch", Input: map[string]any{"url": raw}}}, {Kind: llm.EventDone, StopReason: "tool_calls"}}
	}}
	engine := New(cfg, model, rec)
	var started, finished string
	result := engine.RunTurn(t.Context(), TurnRequest{Prompt: "read guide"}, nil, func(e Event) {
		if e.Kind == EventToolStart {
			started = e.Tool.Text
		}
		if e.Kind == EventToolFinish && e.Tool.Status == sessions.ToolDenied {
			finished = e.Tool.Text
		}
	})
	if result.Outcome != TurnPermissionDenied || started != "https://docs.test/guide" || finished == "" || strings.Contains(finished, "SECRET") {
		t.Fatalf("result=%+v start=%q finish=%q", result, started, finished)
	}
	if got := toolTarget("web_fetch", map[string]any{"url": "https://user:SECRET@docs.test/guide?key=SECRET#SECRET"}); got != started {
		t.Fatal(got)
	}
}

// P1-4 / P1-5 / P2-1 回归：HTTP 200 SSE 中途 429 在首段输出前触发重试时，
// 失败尝试必须先关闭流并完成 attempt 1 的 RequestAudit（CaptureSummary）与 UsageAudit（failed + 同帧用量），
// 再触发 RetryNotify 推进到 attempt 2，且 EffectiveOptions 正确记录 stream_options。
func TestRunnerSSERetryAuditsFailedAttemptBeforeRetryNotify(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if hits.Add(1) == 1 {
			io.WriteString(w, `data: {"usage":{"prompt_tokens":17,"completion_tokens":0},"error":{"code":429,"message":"rate limited"}}`+"\n\n")
			io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"recovered"},"finish_reason":"stop"}]}`+"\n\n")
		io.WriteString(w, `data: {"choices":[],"usage":{"prompt_tokens":23,"completion_tokens":4}}`+"\n\n")
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)

	t.Setenv("TEST_SSE_RETRY_KEY", "sk-test")
	provider, err := llm.NewProvider("openai-compat", "openai/gpt-5", srv.URL, "TEST_SSE_RETRY_KEY", llm.WithRetries(1))
	if err != nil {
		t.Fatal(err)
	}
	rec := sessions.New(t.TempDir())
	defer rec.Close()
	engine := New(config.RuntimeConfig{
		Base:      t.TempDir(),
		Mode:      permission.ModeDefault,
		Selection: config.Selection{Name: "openrouter", Protocol: "openai-compat", Model: "openai/gpt-5", BaseURL: srv.URL},
	}, provider, rec)

	res := engine.RunTurn(t.Context(), TurnRequest{Prompt: "ping"}, nil, nil)
	if res.Outcome != TurnOK || res.Answer != "recovered" || hits.Load() != 2 {
		t.Fatalf("RunTurn failed: res=%+v hits=%d", res, hits.Load())
	}

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	audit, err := sessions.ReadAudit(f, res.SessionID, 1)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	if len(audit.Requests) != 2 {
		t.Fatalf("want 2 request audits, got %+v", audit.Requests)
	}
	if audit.Requests[0].Attempt != 1 || audit.Requests[0].CallKind != sessions.UsageMain || audit.Requests[0].CaptureMode != sessions.CaptureSummary {
		t.Fatalf("attempt 1 request audit corrupted: %+v", audit.Requests[0])
	}
	if audit.Requests[1].Attempt != 2 || audit.Requests[1].CallKind != sessions.UsageRetry || audit.Requests[1].CaptureMode != sessions.CaptureSummary {
		t.Fatalf("attempt 2 request audit corrupted: %+v", audit.Requests[1])
	}
	so, _ := audit.Requests[0].EffectiveOptions["stream_options"].(map[string]any)
	if so["include_usage"] != true {
		t.Fatalf("request audit missing stream_options.include_usage=true: %+v", audit.Requests[0].EffectiveOptions)
	}
	if len(audit.Usage) != 2 {
		t.Fatalf("want 2 usage audits, got %+v", audit.Usage)
	}
	if audit.Usage[0].Attempt != 1 || audit.Usage[0].CallKind != sessions.UsageMain || audit.Usage[0].Outcome != sessions.UsageFailed ||
		audit.Usage[0].Input == nil || *audit.Usage[0].Input != 17 {
		t.Fatalf("attempt 1 usage audit wrong: %+v", audit.Usage[0])
	}
	if audit.Usage[1].Attempt != 2 || audit.Usage[1].CallKind != sessions.UsageRetry || audit.Usage[1].Outcome != sessions.UsageOK ||
		audit.Usage[1].Input == nil || *audit.Usage[1].Input != 23 || audit.Usage[1].Output == nil || *audit.Usage[1].Output != 4 {
		t.Fatalf("attempt 2 usage audit wrong: %+v", audit.Usage[1])
	}
}
