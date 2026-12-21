package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

// P1-2 + P2-6 回归：并发子代理不得篡改父模型定位 t.position.Attempt，父 task ToolAuditEvent
// 始终归属 1/1/1，并发子代理请求各自获得唯一 Attempt，且事件流严格满足 Start -> Progress* -> Finish。
func TestRunnerTaskParentToolAuditPositionAndStrictEventOrder(t *testing.T) {
	base := t.TempDir()
	rec := sessions.New(t.TempDir())
	defer rec.Close()

	var pTurn atomic.Int32
	model := scriptedTaskModel{
		stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
			if pTurn.Add(1) == 1 {
				return []llm.StreamEvent{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "t-a", Name: "task", Input: map[string]any{"prompt": "alpha"}}},
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "t-b", Name: "task", Input: map[string]any{"prompt": "beta"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			}
			return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}}
		},
		gen: func(_ context.Context, _ string, _ []llm.ToolInfo, msgs []llm.Message) (llm.Result, error) {
			return llm.Result{Text: "ok:" + msgs[0].Blocks[0].Text}, nil
		},
	}

	engine := New(config.RuntimeConfig{
		Base:      base,
		Mode:      permission.ModeDefault,
		Selection: config.Selection{Model: "m"},
		Agent:     config.AgentSpec{ParallelTools: true, LoopDetection: true},
	}, model, rec)

	seenStart := make(map[string]bool)
	seenFinish := make(map[string]bool)
	progressCounts := make(map[string]int)
	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "run two"}, nil, func(ev Event) {
		switch ev.Kind {
		case EventToolStart:
			if seenStart[ev.Tool.CallID] {
				t.Errorf("duplicate EventToolStart for %s", ev.Tool.CallID)
			}
			seenStart[ev.Tool.CallID] = true
		case EventToolProgress:
			if !seenStart[ev.Tool.CallID] {
				t.Errorf("EventToolProgress arrived BEFORE EventToolStart for %s: %q", ev.Tool.CallID, ev.Tool.Text)
			}
			if seenFinish[ev.Tool.CallID] {
				t.Errorf("EventToolProgress arrived AFTER EventToolFinish for %s: %q", ev.Tool.CallID, ev.Tool.Text)
			}
			progressCounts[ev.Tool.CallID]++
		case EventToolFinish:
			if !seenStart[ev.Tool.CallID] {
				t.Errorf("EventToolFinish arrived BEFORE EventToolStart for %s", ev.Tool.CallID)
			}
			seenFinish[ev.Tool.CallID] = true
		}
	})
	if res.Outcome != TurnOK {
		t.Fatalf("unexpected outcome: %+v", res)
	}
	for _, cid := range []string{"t-a", "t-b"} {
		if progressCounts[cid] == 0 {
			t.Fatalf("expected progress events for %s", cid)
		}
	}

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	report, err := sessions.ReadAudit(f, res.SessionID, 1)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	if len(report.Tools) != 2 {
		t.Fatalf("expected 2 parent ToolAuditEvents, got %+v", report.Tools)
	}
	for _, tl := range report.Tools {
		if tl.UserTurn != 1 || tl.ModelTurn != 1 || tl.Attempt != 1 {
			t.Fatalf("parent task ToolAuditEvent %s stamped at %d/%d/%d, want 1/1/1", tl.CallID, tl.UserTurn, tl.ModelTurn, tl.Attempt)
		}
	}
	childAttempts := make(map[int]bool)
	for _, r := range report.Requests {
		if r.CallKind == sessions.UsageSubagent {
			if r.ModelTurn != 1 || r.Attempt < 2 {
				t.Fatalf("child RequestAuditEvent got unexpected position: %+v", r)
			}
			if childAttempts[r.Attempt] {
				t.Fatalf("duplicate child Attempt %d in %+v", r.Attempt, report.Requests)
			}
			childAttempts[r.Attempt] = true
		}
	}
	if len(childAttempts) != 2 {
		t.Fatalf("expected 2 distinct child attempts, got %v", childAttempts)
	}
}

// P2-6 + P2-A 单测：显式验证抢跑在 Start 之前的 Progress 会被缓冲并在 Start 后按序冲刷，
// Finish 之后迟到 Progress 被丢弃，且同一 uintptr 键被复用时不会命中已终结的旧门或旧 UI CallID。
func TestToolProgressGateBuffersEarlyAndDropsLateProgress(t *testing.T) {
	var kinds []string
	tr := &turn{
		emit:          func(ev Event) { kinds = append(kinds, string(ev.Kind)+":"+ev.Tool.CallID+":"+ev.Tool.Text) },
		toolLifecycle: make(map[toolInvocation]*toolProgressGate),
		toolUICallIDs: make(map[toolInvocation]string),
		usedUICallIDs: make(map[string]struct{}),
	}
	args := map[string]any{"prompt": "p"}
	inv := invocation("task", args)

	uiID1, gate1 := tr.bindTaskProgress(inv, "c1")
	tr.publishToolProgress(gate1, Event{Kind: EventToolProgress, Tool: &ToolEvent{CallID: uiID1, Name: "task", Text: "early-1"}})
	tr.publishToolProgress(gate1, Event{Kind: EventToolProgress, Tool: &ToolEvent{CallID: uiID1, Name: "task", Text: "early-2"}})
	if len(kinds) != 0 {
		t.Fatalf("early progress leaked before start: %v", kinds)
	}

	tr.mu.Lock()
	tr.send(Event{Kind: EventToolStart, Tool: &ToolEvent{CallID: uiID1, Name: "task", Text: "start"}})
	tr.markToolStartedLocked(inv)
	tr.mu.Unlock()

	tr.publishToolProgress(gate1, Event{Kind: EventToolProgress, Tool: &ToolEvent{CallID: uiID1, Name: "task", Text: "live-3"}})

	tr.mu.Lock()
	tr.markToolFinishedLocked(inv)
	delete(tr.toolUICallIDs, inv)
	tr.send(Event{Kind: EventToolFinish, Tool: &ToolEvent{CallID: uiID1, Name: "task", Text: "finish"}})
	tr.mu.Unlock()

	// 旧门持有者迟到进度仍被丢弃。
	tr.publishToolProgress(gate1, Event{Kind: EventToolProgress, Tool: &ToolEvent{CallID: uiID1, Name: "task", Text: "late-4"}})

	// 模拟 GC 回收并复用完全相同的 uintptr 地址：新调用必须拿到全新门与全新 UI CallID。
	uiID2, gate2 := tr.bindTaskProgress(inv, "c1")
	if gate2 == gate1 || uiID2 == uiID1 {
		t.Fatalf("recycled uintptr reused stale gate or UI CallID: uiID1=%q uiID2=%q sameGate=%v", uiID1, uiID2, gate1 == gate2)
	}
	tr.mu.Lock()
	tr.send(Event{Kind: EventToolStart, Tool: &ToolEvent{CallID: uiID2, Name: "task", Text: "start2"}})
	tr.markToolStartedLocked(inv)
	tr.mu.Unlock()
	tr.publishToolProgress(gate2, Event{Kind: EventToolProgress, Tool: &ToolEvent{CallID: uiID2, Name: "task", Text: "live2"}})

	want := "tool_start:c1:start|tool_progress:c1:early-1|tool_progress:c1:early-2|tool_progress:c1:live-3|tool_finish:c1:finish|tool_start:c1#1:start2|tool_progress:c1#1:live2"
	if got := strings.Join(kinds, "|"); got != want {
		t.Fatalf("event order = %q, want %q", got, want)
	}
}

// P2-A 回归：24 轮连续工具调用穿插 runtime.GC()，验证 uintptr 键清理彻底，零丢失进度、零 UI CallID 冲突。
func TestRunnerTaskMultiRoundGCRecyclePreservesProgressAndUniqueUIIDs(t *testing.T) {
	const rounds = 24
	base := t.TempDir()
	var pTurn atomic.Int32
	model := scriptedTaskModel{
		stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
			runtime.GC()
			n := int(pTurn.Add(1))
			if n <= rounds {
				return []llm.StreamEvent{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{
						ID:    "",
						Name:  "task",
						Input: map[string]any{"prompt": fmt.Sprintf("round-%d", n)},
					}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			}
			return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "all 24 done"}, {Kind: llm.EventDone, StopReason: "stop"}}
		},
		gen: func(_ context.Context, _ string, _ []llm.ToolInfo, msgs []llm.Message) (llm.Result, error) {
			return llm.Result{Text: "ok:" + msgs[0].Blocks[0].Text}, nil
		},
	}

	engine := New(config.RuntimeConfig{
		Base:      base,
		Mode:      permission.ModeDefault,
		Selection: config.Selection{Model: "m"},
		Agent:     config.AgentSpec{ParallelTools: true, LoopDetection: false},
	}, model, sessions.New(""))

	seenStarts := make(map[string]bool)
	progByID := make(map[string]int)
	finishCount := 0
	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "24 gc rounds"}, nil, func(ev Event) {
		switch ev.Kind {
		case EventToolStart:
			if ev.Tool.CallID == "" || seenStarts[ev.Tool.CallID] {
				t.Errorf("empty or recycled UI CallID on start: %q", ev.Tool.CallID)
			}
			seenStarts[ev.Tool.CallID] = true
		case EventToolProgress:
			progByID[ev.Tool.CallID]++
		case EventToolFinish:
			finishCount++
		}
	})
	if res.Outcome != TurnOK || finishCount != rounds || len(seenStarts) != rounds {
		t.Fatalf("res=%+v finishCount=%d uniqueStarts=%d", res, finishCount, len(seenStarts))
	}
	for id := range seenStarts {
		if progByID[id] == 0 {
			t.Fatalf("lost EventToolProgress for round UI CallID %q (stale uintptr hit?)", id)
		}
	}
}

// P1-4 回归：并发子代理同时写同一路径文件时由 t.writeMu 串行化，不破坏 /undo 快照连续性且能无冲突回滚。
func TestRunnerTaskConcurrentSamePathWritesPreserveUndoContinuity(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "shared.txt")
	if err := os.WriteFile(target, []byte("initial\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var pTurn atomic.Int32
	var steps sync.Map
	model := scriptedTaskModel{
		stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
			if pTurn.Add(1) == 1 {
				return []llm.StreamEvent{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "w-a", Name: "task", Input: map[string]any{"prompt": "write-a"}}},
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "w-b", Name: "task", Input: map[string]any{"prompt": "write-b"}}},
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "w-c", Name: "task", Input: map[string]any{"prompt": "write-c"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			}
			return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "all wrote"}, {Kind: llm.EventDone, StopReason: "stop"}}
		},
		gen: func(_ context.Context, _ string, _ []llm.ToolInfo, msgs []llm.Message) (llm.Result, error) {
			key := msgs[0].Blocks[0].Text
			v, _ := steps.LoadOrStore(key, new(atomic.Int32))
			if v.(*atomic.Int32).Add(1) == 1 {
				return llm.Result{ToolCalls: []llm.ToolCall{{
					ID:    "wf-" + key,
					Name:  "write_file",
					Input: map[string]any{"path": "shared.txt", "content": "content-" + key + "\n"},
				}}}, nil
			}
			return llm.Result{Text: "done-" + key}, nil
		},
	}

	engine := New(config.RuntimeConfig{
		Base:      base,
		Mode:      permission.ModeYolo,
		Selection: config.Selection{Model: "m"},
		Agent:     config.AgentSpec{ParallelTools: true, LoopDetection: true},
	}, model, sessions.New(""))
	if res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "concurrent writes"}, nil, nil); res.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", res)
	}
	undoRes, err := engine.UndoLastTurn(context.Background())
	if err != nil {
		t.Fatalf("UndoLastTurn failed (continuity broken?): %v (%+v)", err, undoRes)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "initial\n" {
		t.Fatalf("shared.txt = %q (err=%v), want initial", got, err)
	}
}

// P2-1 回归：子代理模型请求继承 max_tokens，且仅在 anthropic 协议时携带 prompt_cache。
func TestRunnerTaskForwardsMaxTokensAndProtocolPromptCache(t *testing.T) {
	for _, tc := range []struct {
		protocol       string
		wantCacheField bool
	}{
		{"anthropic", true},
		{"openai-compat", false},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			var gotOpts map[string]any
			var pTurn atomic.Int32
			model := optCaptureModel{
				stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
					if pTurn.Add(1) == 1 {
						return []llm.StreamEvent{
							{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "t-opt", Name: "task", Input: map[string]any{"prompt": "check opts"}}},
							{Kind: llm.EventDone, StopReason: "tool_calls"},
						}
					}
					return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "ok"}, {Kind: llm.EventDone, StopReason: "stop"}}
				},
				onGen: func(opts map[string]any) { gotOpts = opts },
			}
			engine := New(config.RuntimeConfig{
				Base:      t.TempDir(),
				Mode:      permission.ModeDefault,
				Selection: config.Selection{Protocol: tc.protocol, Model: "m"},
				Agent:     config.AgentSpec{MaxTokens: 2048, PromptCache: true},
			}, model, sessions.New(""))
			if res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "opts"}, nil, nil); res.Outcome != TurnOK {
				t.Fatalf("RunTurn failed: %+v", res)
			}
			if gotOpts["max_tokens"] != 2048 {
				t.Fatalf("child max_tokens = %v, want 2048 (opts=%+v)", gotOpts["max_tokens"], gotOpts)
			}
			_, hasCache := gotOpts["prompt_cache"]
			if hasCache != tc.wantCacheField {
				t.Fatalf("protocol=%s prompt_cache present=%v, want %v (opts=%+v)", tc.protocol, hasCache, tc.wantCacheField, gotOpts)
			}
		})
	}
}

type optCaptureModel struct {
	stream func(context.Context, []llm.Message) []llm.StreamEvent
	onGen  func(map[string]any)
}

func (m optCaptureModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, opts map[string]any) (llm.Result, error) {
	if m.onGen != nil {
		m.onGen(opts)
	}
	return llm.Result{Text: "ok"}, nil
}

func (m optCaptureModel) GenerateStream(ctx context.Context, _ string, _ []llm.ToolInfo, msgs []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return func(yield func(llm.StreamEvent) bool) {
		for _, ev := range m.stream(ctx, msgs) {
			if !yield(ev) {
				return
			}
		}
	}, nil
}

// P2-2 回归：子代理 HTTP 500 重试时，重试请求与用量审计的 CallKind 同步为 "retry" 且保留 SubagentCallID；
// 子代理 permission_decision 同步落盘 subagent_call_id。
func TestRunnerTaskRetryCallKindAlignmentAndPermissionAttribution(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "r.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	globalCfg := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("MINICODE_CONFIG", globalCfg)
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(t.TempDir(), "trust.json"))
	t.Setenv("RETRY_SUB_KEY", "test-key")

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			http.Error(w, "transient error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if n == 2 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "sub1", "model": "retry-m",
				"choices": []map[string]any{{
					"index": 0, "finish_reason": "tool_calls",
					"message": map[string]any{
						"role": "assistant", "content": "",
						"tool_calls": []map[string]any{{"id": "c1", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"r.txt"}`}}},
					},
				}},
				"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 5},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "sub2", "model": "retry-m",
			"choices": []map[string]any{{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "recovered"}}},
			"usage":   map[string]any{"prompt_tokens": 30, "completion_tokens": 6},
		})
	}))
	defer srv.Close()

	if err := os.WriteFile(globalCfg, []byte(fmt.Sprintf(
		"[provider.flaky]\nprotocol = \"openai-compat\"\nbase_url = %q\napi_key_env = \"RETRY_SUB_KEY\"\nmodel = \"retry-m\"\n",
		srv.URL,
	)), 0o600); err != nil {
		t.Fatal(err)
	}

	var pTurn atomic.Int32
	model := scriptedTaskModel{
		stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
			if pTurn.Add(1) == 1 {
				return []llm.StreamEvent{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "call_retry_sub", Name: "task", Input: map[string]any{"prompt": "read r.txt", "model": "flaky"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			}
			return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}}
		},
	}

	rec := sessions.New(t.TempDir())
	defer rec.Close()
	cfg, err := config.LoadRuntime(base, config.RuntimeOverrides{Provider: "flaky"})
	if err != nil {
		t.Fatalf("LoadRuntime: %v", err)
	}
	cfg.Agent.APIRetries = 1
	engine := New(cfg, model, rec)
	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "retry test"}, nil, nil)
	if res.Outcome != TurnOK {
		t.Fatalf("unexpected outcome: %+v", res)
	}

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	report, err := sessions.ReadAudit(f, res.SessionID, 1)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	var sawRetryReq, sawRetryUsage bool
	for _, r := range report.Requests {
		if r.SubagentCallID == "call_retry_sub" && r.CallKind == sessions.UsageRetry {
			sawRetryReq = true
		}
	}
	for _, u := range report.Usage {
		if u.SubagentCallID == "call_retry_sub" && u.CallKind == sessions.UsageRetry {
			sawRetryUsage = true
		}
	}
	if !sawRetryReq || !sawRetryUsage {
		t.Fatalf("retry CallKind mismatch: sawRetryReq=%v sawRetryUsage=%v\nreqs=%+v\nusage=%+v", sawRetryReq, sawRetryUsage, report.Requests, report.Usage)
	}

	raw, err := os.ReadFile(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"type":"permission_decision"`) || !strings.Contains(string(raw), `"subagent_call_id":"call_retry_sub"`) {
		t.Fatalf("child permission_decision missing subagent_call_id:\n%s", raw)
	}
}

// P2-3 回归：已放行的子代理 run_command 即使非零退出或中途取消，/undo 仍须如实报告 HadCommands=true。
func TestRunnerTaskFailedOrInterruptedChildCommandMarksHadCommands(t *testing.T) {
	base := t.TempDir()
	var pTurn, cTurn atomic.Int32
	model := scriptedTaskModel{
		stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
			if pTurn.Add(1) == 1 {
				return []llm.StreamEvent{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "t-failcmd", Name: "task", Input: map[string]any{"prompt": "write and fail cmd"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			}
			return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}}
		},
		gen: func(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message) (llm.Result, error) {
			if cTurn.Add(1) == 1 {
				return llm.Result{ToolCalls: []llm.ToolCall{
					{ID: "w1", Name: "write_file", Input: map[string]any{"path": "f.txt", "content": "v1"}},
					{ID: "c1", Name: "run_command", Input: map[string]any{"command": "exit 1"}},
				}}, nil
			}
			return llm.Result{Text: "cmd failed"}, nil
		},
	}

	engine := New(config.RuntimeConfig{Base: base, Mode: permission.ModeYolo, Selection: config.Selection{Model: "m"}}, model, sessions.New(""))
	if res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "run failing cmd"}, nil, nil); res.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", res)
	}
	undoRes, err := engine.UndoLastTurn(context.Background())
	if err != nil {
		t.Fatalf("UndoLastTurn: %v", err)
	}
	if !undoRes.HadCommands {
		t.Fatalf("expected HadCommands=true after permitted non-zero child run_command: %+v", undoRes)
	}

	// 中途被 ctx 取消的已放行空 CallID 子代理 run_command 同样须标记 HadCommands=true。
	base2 := t.TempDir()
	startedFlag := filepath.Join(base2, "cmd.started")
	var pTurn2, cTurn2 atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	model2 := scriptedTaskModel{
		stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
			if pTurn2.Add(1) == 1 {
				return []llm.StreamEvent{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "t-intcmd", Name: "task", Input: map[string]any{"prompt": "write then sleep"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			}
			return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}}
		},
		gen: func(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message) (llm.Result, error) {
			if cTurn2.Add(1) == 1 {
				return llm.Result{ToolCalls: []llm.ToolCall{
					{ID: "w2", Name: "write_file", Input: map[string]any{"path": "f2.txt", "content": "v1"}},
					{ID: "", Name: "run_command", Input: map[string]any{"command": fmt.Sprintf("touch %q; sleep 10", startedFlag)}},
				}}, nil
			}
			return llm.Result{Text: "done"}, nil
		},
	}
	engine2 := New(config.RuntimeConfig{Base: base2, Mode: permission.ModeYolo, Selection: config.Selection{Model: "m"}}, model2, sessions.New(""))
	go func() {
		for {
			if _, err := os.Stat(startedFlag); err == nil {
				cancel()
				return
			}
			if ctx.Err() != nil {
				return
			}
		}
	}()
	res2 := engine2.RunTurn(ctx, TurnRequest{Prompt: "interrupt cmd"}, nil, nil)
	if res2.Outcome != TurnInterrupted {
		t.Fatalf("expected TurnInterrupted, got %+v", res2)
	}
	undoRes2, err := engine2.UndoLastTurn(context.Background())
	if err != nil {
		t.Fatalf("UndoLastTurn(interrupted): %v", err)
	}
	if !undoRes2.HadCommands {
		t.Fatalf("expected HadCommands=true after interrupted empty-ID child run_command: %+v", undoRes2)
	}

	// 被 TTY 交互黑名单在启动前拒绝的命令（如 top）绝不误标 HadCommands=true。
	base3 := t.TempDir()
	var pTurn3, cTurn3 atomic.Int32
	model3 := scriptedTaskModel{
		stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
			if pTurn3.Add(1) == 1 {
				return []llm.StreamEvent{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "t-tty", Name: "task", Input: map[string]any{"prompt": "write then top"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			}
			return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}}
		},
		gen: func(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message) (llm.Result, error) {
			if cTurn3.Add(1) == 1 {
				return llm.Result{ToolCalls: []llm.ToolCall{
					{ID: "w3", Name: "write_file", Input: map[string]any{"path": "f3.txt", "content": "v1"}},
					{ID: "c3", Name: "run_command", Input: map[string]any{"command": "top"}},
				}}, nil
			}
			return llm.Result{Text: "top blocked"}, nil
		},
	}
	engine3 := New(config.RuntimeConfig{Base: base3, Mode: permission.ModeYolo, Selection: config.Selection{Model: "m"}}, model3, sessions.New(""))
	if res3 := engine3.RunTurn(context.Background(), TurnRequest{Prompt: "tty blocked cmd"}, nil, nil); res3.Outcome != TurnOK {
		t.Fatalf("RunTurn(top) failed: %+v", res3)
	}
	undoRes3, err := engine3.UndoLastTurn(context.Background())
	if err != nil {
		t.Fatalf("UndoLastTurn(top): %v", err)
	}
	if undoRes3.HadCommands {
		t.Fatalf("TTY-rejected pre-exec command 'top' must not mark HadCommands=true: %+v", undoRes3)
	}
}

// P2-4 回归：子代理修改文件后，父会话活 ReadTracker 立即失效且 --resume 恢复后不再复活旧读授权。
func TestRunnerTaskChildWriteInvalidatesParentReadTrackerLiveAndOnResume(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target.txt")
	if err := os.WriteFile(target, []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sessRoot := t.TempDir()
	rec := sessions.New(sessRoot)
	defer rec.Close()

	var pTurn, cTurn atomic.Int32
	model := scriptedTaskModel{
		stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
			switch pTurn.Add(1) {
			case 1:
				return []llm.StreamEvent{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "r1", Name: "read_file", Input: map[string]any{"path": "target.txt"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			case 2:
				return []llm.StreamEvent{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "t1", Name: "task", Input: map[string]any{"prompt": "update target.txt"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			default:
				return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}}
			}
		},
		gen: func(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message) (llm.Result, error) {
			if cTurn.Add(1) == 1 {
				return llm.Result{ToolCalls: []llm.ToolCall{{
					ID: "cw1", Name: "write_file", Input: map[string]any{"path": "target.txt", "content": "v2\n"},
				}}}, nil
			}
			return llm.Result{Text: "updated"}, nil
		},
	}

	cfg := config.RuntimeConfig{Base: base, Mode: permission.ModeYolo, Selection: config.Selection{Model: "m"}}
	engine := New(cfg, model, rec)
	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "read then subagent write"}, nil, nil)
	if res.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", res)
	}

	abs, err := tools.ResolveIn(base, "target.txt")
	if err != nil {
		t.Fatal(err)
	}
	if engine.reads.Seen(abs) {
		t.Fatalf("live parent ReadTracker still marked %s as seen after child write", abs)
	}

	// 新引擎 Resume 同一会话后，target.txt 必须仍未在 ReadTracker 中。
	rec.Close()
	resumed := New(cfg, model, sessions.New(sessRoot))
	defer resumed.Close()
	if _, err := resumed.Resume(res.SessionID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.reads.Seen(abs) {
		t.Fatalf("resumed ReadTracker resurrected stale read permission for %s", abs)
	}
}

// P2-5 + P2-3 回归：即使模型返回重复或空 CallID，各并行 task 调用既保留各自摘要，
// 也分配本回合唯一的 UI ToolEvent.CallID（保持 Start/Progress/Finish 一致且活跃计数 0->1->2->1->0），
// 同时在审计落盘中忠实保留原始 CallID。
func TestRunnerTaskDuplicateOrEmptyCallIDsKeepDistinctSummariesAndUIIDs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rawID string
	}{
		{"empty call IDs", ""},
		{"duplicate call IDs", "dup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			rec := sessions.New(t.TempDir())
			defer rec.Close()
			var pTurn atomic.Int32
			model := scriptedTaskModel{
				stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
					if pTurn.Add(1) == 1 {
						return []llm.StreamEvent{
							{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: tc.rawID, Name: "task", Input: map[string]any{"prompt": "first job"}}},
							{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: tc.rawID, Name: "task", Input: map[string]any{"prompt": "second job"}}},
							{Kind: llm.EventDone, StopReason: "tool_calls"},
						}
					}
					return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}}
				},
				gen: func(_ context.Context, _ string, _ []llm.ToolInfo, msgs []llm.Message) (llm.Result, error) {
					return llm.Result{Text: "ok:" + msgs[0].Blocks[0].Text}, nil
				},
			}

			engine := New(config.RuntimeConfig{
				Base:      base,
				Mode:      permission.ModeDefault,
				Selection: config.Selection{Model: "m"},
				Agent:     config.AgentSpec{ParallelTools: true, LoopDetection: true},
			}, model, rec)

			var summaries []string
			active := make(map[string]bool)
			startIDs := make(map[string]bool)
			progIDs := make(map[string]bool)
			finishIDs := make(map[string]bool)
			maxActive := 0
			res := engine.RunTurn(context.Background(), TurnRequest{Prompt: tc.name}, nil, func(ev Event) {
				switch ev.Kind {
				case EventToolStart:
					if ev.Tool.CallID == "" {
						t.Errorf("UI EventToolStart must never have empty CallID")
					}
					startIDs[ev.Tool.CallID] = true
					active[ev.Tool.CallID] = true
					if len(active) > maxActive {
						maxActive = len(active)
					}
				case EventToolProgress:
					if !active[ev.Tool.CallID] {
						t.Errorf("progress for unknown/inactive UI CallID %q", ev.Tool.CallID)
					}
					progIDs[ev.Tool.CallID] = true
				case EventToolFinish:
					if !active[ev.Tool.CallID] {
						t.Errorf("finish for unknown/inactive UI CallID %q", ev.Tool.CallID)
					}
					delete(active, ev.Tool.CallID)
					finishIDs[ev.Tool.CallID] = true
					summaries = append(summaries, ev.Tool.Text)
				}
			})
			if res.Outcome != TurnOK || len(summaries) != 2 {
				t.Fatalf("res=%+v summaries=%v", res, summaries)
			}
			if len(startIDs) != 2 || len(progIDs) != 2 || len(finishIDs) != 2 || len(active) != 0 {
				t.Fatalf("UI CallIDs collided: start=%v prog=%v finish=%v remaining=%v", startIDs, progIDs, finishIDs, active)
			}
			joined := strings.Join(summaries, " || ")
			if !strings.Contains(joined, "first job") || !strings.Contains(joined, "second job") {
				t.Fatalf("duplicate/empty CallIDs clobbered task summaries: %v", summaries)
			}

			// 审计层仍忠实记录供应商原始 CallID。
			f, err := os.Open(rec.Path())
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			report, err := sessions.ReadAudit(f, res.SessionID, 1)
			if err != nil {
				t.Fatalf("ReadAudit: %v", err)
			}
			if len(report.Tools) != 2 || report.Tools[0].CallID != tc.rawID || report.Tools[1].CallID != tc.rawID {
				t.Fatalf("ToolAuditEvent.CallID should stay faithful to raw %q: %+v", tc.rawID, report.Tools)
			}
		})
	}
}

// P2-2 回归：子代理触发上下文超窗压缩时，压缩请求携带 max_tokens、归属 call_kind="compact" + subagent_call_id，
// 且压缩 token 严格单次计账（不被 history.Compact 外层 Accounted 重复统计）。
func TestRunnerTaskChildCompactionOptionsAttributionAndNoDoubleCount(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "f.txt"), []byte("payload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	globalCfg := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("MINICODE_CONFIG", globalCfg)
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(t.TempDir(), "trust.json"))
	t.Setenv("COMPACT_SUB_KEY", "test-key")

	var hits atomic.Int32
	var compactMaxTokens atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
			Messages  []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		// 识别压缩摘要请求（无工具 + CompactPrompt 系统提示）。
		if len(body.Tools) == 0 && len(body.Messages) > 0 && fmt.Sprint(body.Messages[0].Content) == config.CompactPrompt {
			compactMaxTokens.Store(int64(body.MaxTokens))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "cmp-1", "model": "cmp-m",
				"choices": []map[string]any{{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "compacted summary"}}},
				"usage":   map[string]any{"prompt_tokens": 50, "completion_tokens": 10},
			})
			return
		}
		n := hits.Add(1)
		// 前 4 轮执行 read_file 凑够安全压缩边界，第 5 次返回超窗 400 强制触发压缩，第 6 次（压缩后重试）返回最终答案。
		if n <= 4 {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": fmt.Sprintf("t%d", n), "model": "cmp-m",
				"choices": []map[string]any{{
					"index": 0, "finish_reason": "tool_calls",
					"message": map[string]any{
						"role": "assistant", "content": "",
						"tool_calls": []map[string]any{{"id": fmt.Sprintf("r%d", n), "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"f.txt"}`}}},
					},
				}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
			})
			return
		}
		if n == 5 {
			http.Error(w, `{"error":{"message":"context_length_exceeded"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "final", "model": "cmp-m",
			"choices": []map[string]any{{"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "finished after compaction"}}},
			"usage":   map[string]any{"prompt_tokens": 20, "completion_tokens": 8},
		})
	}))
	defer srv.Close()

	if err := os.WriteFile(globalCfg, []byte(fmt.Sprintf(
		"[provider.cmp]\nprotocol = \"openai-compat\"\nbase_url = %q\napi_key_env = \"COMPACT_SUB_KEY\"\nmodel = \"cmp-m\"\n",
		srv.URL,
	)), 0o600); err != nil {
		t.Fatal(err)
	}

	var pTurn atomic.Int32
	model := scriptedTaskModel{
		stream: func(_ context.Context, _ []llm.Message) []llm.StreamEvent {
			if pTurn.Add(1) == 1 {
				return []llm.StreamEvent{
					{Kind: llm.EventUsage, Usage: llm.Usage{Input: 100, Output: 20, InputKnown: true, OutputKnown: true}},
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "call_compact_sub", Name: "task", Input: map[string]any{"prompt": "overflow and compact", "model": "cmp"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			}
			return []llm.StreamEvent{
				{Kind: llm.EventUsage, Usage: llm.Usage{Input: 100, Output: 20, InputKnown: true, OutputKnown: true}},
				{Kind: llm.EventTextDelta, Text: "all done"},
				{Kind: llm.EventDone, StopReason: "stop"},
			}
		},
	}

	rec := sessions.New(t.TempDir())
	defer rec.Close()
	cfg, err := config.LoadRuntime(base, config.RuntimeOverrides{Provider: "cmp"})
	if err != nil {
		t.Fatalf("LoadRuntime: %v", err)
	}
	cfg.Agent.MaxTokens = 1234
	cfg.Agent.APIRetries = 0
	engine := New(cfg, model, rec)

	var finishSummary string
	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "run compacting subagent"}, nil, func(ev Event) {
		if ev.Kind == EventToolFinish {
			finishSummary = ev.Tool.Text
		}
	})
	if res.Outcome != TurnOK {
		t.Fatalf("unexpected outcome: %+v", res)
	}
	if compactMaxTokens.Load() != 1234 {
		t.Fatalf("child compaction request max_tokens = %d, want 1234", compactMaxTokens.Load())
	}
	// 总计账严格无双倍：parent(200 in, 40 out) + subagent 4 turns(40 in, 20 out) + compact(50 in, 10 out) + final(20 in, 8 out) = 310 in, 78 out。
	if res.Usage.Input != 310 || res.Usage.Output != 78 {
		t.Fatalf("compaction usage double-counted or wrong: %+v", res.Usage)
	}
	// 子代理摘要 token = 110 in + 38 out = 148 tok（严格单次计数）。
	if !strings.Contains(finishSummary, "148 tok") {
		t.Fatalf("subagent summary token count double-counted or wrong: %q", finishSummary)
	}

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	report, err := sessions.ReadAudit(f, res.SessionID, 1)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	compactReqs, compactUsages, retryReqs, retryUsages := 0, 0, 0, 0
	for _, r := range report.Requests {
		if r.SubagentCallID != "call_compact_sub" {
			continue
		}
		switch r.CallKind {
		case sessions.UsageCompact:
			compactReqs++
			if len(r.InstructionSources) != 1 || r.InstructionSources[0] != "built-in compaction prompt" {
				t.Fatalf("bad compaction InstructionSources: %+v", r.InstructionSources)
			}
		case sessions.UsageRetry:
			retryReqs++
		}
	}
	for _, u := range report.Usage {
		if u.SubagentCallID != "call_compact_sub" {
			continue
		}
		switch u.CallKind {
		case sessions.UsageCompact:
			compactUsages++
			if u.Input == nil || *u.Input != 50 || u.Output == nil || *u.Output != 10 {
				t.Fatalf("bad compaction UsageAuditEvent: %+v", u)
			}
		case sessions.UsageRetry:
			retryUsages++
			if u.Input == nil || *u.Input != 20 || u.Output == nil || *u.Output != 8 {
				t.Fatalf("bad post-overflow retry UsageAuditEvent: %+v", u)
			}
		}
	}
	if compactReqs != 1 || compactUsages != 1 {
		t.Fatalf("expected exactly 1 compact req & usage for subagent, got reqs=%d usages=%d\nreqs=%+v\nusage=%+v", compactReqs, compactUsages, report.Requests, report.Usage)
	}
	if retryReqs != 1 || retryUsages != 1 {
		t.Fatalf("expected exactly 1 post-overflow retry req & usage for subagent, got reqs=%d usages=%d\nreqs=%+v\nusage=%+v", retryReqs, retryUsages, report.Requests, report.Usage)
	}
}

// P2-B 回归：子代理输出撞 max_tokens 触发自动续写时，续写请求的 request_audit 与 usage_audit
// 均标记 call_kind="continuation" 并保留 subagent_call_id，且 token 严格单次计账。
func TestRunnerTaskChildContinuationAttributionAndNoDoubleCount(t *testing.T) {
	base := t.TempDir()
	rec := sessions.New(t.TempDir())
	defer rec.Close()

	var pTurn, cTurn atomic.Int32
	model := scriptedTaskModel{
		stream: func(_ context.Context, msgs []llm.Message) []llm.StreamEvent {
			if pTurn.Add(1) == 1 {
				return []llm.StreamEvent{
					{Kind: llm.EventUsage, Usage: llm.Usage{Input: 100, Output: 10, InputKnown: true, OutputKnown: true}},
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "call_cont_sub", Name: "task", Input: map[string]any{"prompt": "long report"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				}
			}
			last := msgs[len(msgs)-1]
			if len(last.Blocks) == 0 || !strings.Contains(last.Blocks[0].Text, "part 1 part 2") {
				t.Errorf("parent did not receive concatenated continuation report: %+v", last)
			}
			return []llm.StreamEvent{
				{Kind: llm.EventUsage, Usage: llm.Usage{Input: 100, Output: 10, InputKnown: true, OutputKnown: true}},
				{Kind: llm.EventTextDelta, Text: "done"},
				{Kind: llm.EventDone, StopReason: "stop"},
			}
		},
		gen: func(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message) (llm.Result, error) {
			if cTurn.Add(1) == 1 {
				return llm.Result{
					Text:       "part 1 ",
					StopReason: "max_tokens",
					Usage:      llm.Usage{Input: 40, Output: 10, InputKnown: true, OutputKnown: true},
				}, nil
			}
			return llm.Result{
				Text:       "part 2",
				StopReason: "stop",
				Usage:      llm.Usage{Input: 60, Output: 15, InputKnown: true, OutputKnown: true},
			}, nil
		},
	}

	engine := New(config.RuntimeConfig{
		Base:      base,
		Mode:      permission.ModeDefault,
		Selection: config.Selection{Model: "m"},
	}, model, rec)

	var finishSummary string
	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "run continuing subagent"}, nil, func(ev Event) {
		if ev.Kind == EventToolFinish {
			finishSummary = ev.Tool.Text
		}
	})
	if res.Outcome != TurnOK {
		t.Fatalf("unexpected outcome: %+v", res)
	}
	// 总计账严格无双倍：parent(200 in, 20 out) + subagent(40+60=100 in, 10+15=25 out) = 300 in, 45 out。
	if res.Usage.Input != 300 || res.Usage.Output != 45 {
		t.Fatalf("continuation usage double-counted or wrong: %+v", res.Usage)
	}
	if !strings.Contains(finishSummary, "125 tok") {
		t.Fatalf("subagent summary token count mismatch: %q", finishSummary)
	}

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	report, err := sessions.ReadAudit(f, res.SessionID, 1)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	contReqs, contUsages := 0, 0
	for _, r := range report.Requests {
		if r.SubagentCallID == "call_cont_sub" && r.CallKind == sessions.UsageContinuation {
			contReqs++
		}
	}
	for _, u := range report.Usage {
		if u.SubagentCallID == "call_cont_sub" && u.CallKind == sessions.UsageContinuation {
			contUsages++
			if u.Input == nil || *u.Input != 60 || u.Output == nil || *u.Output != 15 {
				t.Fatalf("bad continuation UsageAuditEvent: %+v", u)
			}
		}
	}
	if contReqs != 1 || contUsages != 1 {
		t.Fatalf("expected 1 continuation req & usage, got reqs=%d usages=%d\nreqs=%+v\nusage=%+v", contReqs, contUsages, report.Requests, report.Usage)
	}
}
