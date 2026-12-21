package task

import (
	"context"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

func TestTaskResolveModelAndOnResultSummaryNoDoubleCount(t *testing.T) {
	for _, tc := range []struct {
		name           string
		wrapAccounted  bool
		inputModelName string
		wantReqName    string
	}{
		{"plain default model", false, "", ""},
		{"accounted named provider", true, " fast ", "fast"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := &fakeModel{results: []llm.Result{
				{
					ToolCalls: []llm.ToolCall{{ID: "child-1", Name: "echo", Input: map[string]any{"msg": "hi"}}},
					Usage:     llm.Usage{Input: 120, Output: 30, InputKnown: true, OutputKnown: true},
				},
				{
					Text:  "final concise report",
					Usage: llm.Usage{Input: 200, Output: 50, CacheRead: 40, InputKnown: true, OutputKnown: true, CacheReadKnown: true},
				},
			}}
			var gotReq ModelRequest
			var gotSummary RunSummary
			var onResultCalls int
			deps := testDeps(nil)
			deps.SessionsRoot = ""
			deps.ResolveModel = func(_ context.Context, req ModelRequest) (llm.LanguageModel, string, error) {
				gotReq = req
				var m llm.LanguageModel = raw
				if tc.wrapAccounted {
					m = llm.Accounted(raw, "subagent")
				}
				return m, "resolved-model", nil
			}
			deps.OnResult = func(_ context.Context, s RunSummary) {
				onResultCalls++
				gotSummary = s
			}

			ctx := permission.WithCallID(context.Background(), "parent-call-42")
			tool := NewTool(deps)
			args := map[string]any{"prompt": "inspect module"}
			if tc.inputModelName != "" {
				args["model"] = tc.inputModelName
			}
			out, isErr := tool.Run(ctx, args)
			if isErr || out != "final concise report" {
				t.Fatalf("unexpected result: out=%q isErr=%v", out, isErr)
			}
			if gotReq.Name != tc.wantReqName || gotReq.CallID != "parent-call-42" || gotReq.SubagentID != 1 {
				t.Fatalf("ResolveModel req = %+v", gotReq)
			}
			if onResultCalls != 1 {
				t.Fatalf("OnResult called %d times, want 1", onResultCalls)
			}
			if gotSummary.ID != 1 || gotSummary.CallID != "parent-call-42" || gotSummary.Model != "resolved-model" ||
				gotSummary.Turns != 2 || gotSummary.ToolCalls != 1 || gotSummary.Failed || gotSummary.Interrupted {
				t.Fatalf("unexpected RunSummary: %+v", gotSummary)
			}
			// 严禁双倍计费：两次调用精准合计 Input=320, Output=80, CacheRead=40。
			if gotSummary.Usage.Input != 320 || gotSummary.Usage.Output != 80 || gotSummary.Usage.CacheRead != 40 {
				t.Fatalf("usage double-counted or wrong: %+v", gotSummary.Usage)
			}
		})
	}
}

func TestTaskResolveModelErrorAndEmptyPromptInvokeOnResult(t *testing.T) {
	var summaries []RunSummary
	deps := testDeps(nil)
	deps.ResolveModel = func(_ context.Context, _ ModelRequest) (llm.LanguageModel, string, error) {
		return nil, "", errors.New("untrusted provider rejected")
	}
	deps.OnResult = func(_ context.Context, s RunSummary) {
		summaries = append(summaries, s)
	}
	tl := NewTool(deps)
	ctx := permission.WithCallID(context.Background(), "call-err")
	if _, isErr := tl.Run(ctx, map[string]any{"prompt": "  "}); !isErr {
		t.Fatal("empty prompt must fail")
	}
	if out, isErr := tl.Run(ctx, map[string]any{"prompt": "work", "model": "evil"}); !isErr || !strings.Contains(out, "untrusted provider rejected") {
		t.Fatalf("expected resolve error, got %q isErr=%v", out, isErr)
	}
	if len(summaries) != 2 || !summaries[0].Failed || !summaries[1].Failed || summaries[1].CallID != "call-err" {
		t.Fatalf("expected Failed RunSummary on early error paths: %+v", summaries)
	}
}

func TestTaskToolsetWithCleanupStripsNestedTaskAndAuditsWithoutChildFiles(t *testing.T) {
	sessionsDir := t.TempDir()
	var cleaned atomic.Bool
	var audited []permission.PermissionAudit
	var seenToolNames []string

	model := &fakeModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "check", Input: map[string]any{}}}},
		{Text: "ok"},
	}}
	deps := testDeps(model)
	deps.SessionsRoot = "" // 空 root 绝不创建任何子会话文件
	deps.AuditPermission = func(a permission.PermissionAudit) {
		audited = append(audited, a)
	}
	deps.ToolsetWithCleanup = func(_ context.Context, gate *permission.Gate) ([]tools.Tool, func()) {
		return []tools.Tool{
			{Name: "task", Run: func(context.Context, map[string]any) (string, bool) { return "nested", false }},
			{Name: "check", Action: permission.ActionRead, Run: func(ctx context.Context, _ map[string]any) (string, bool) {
				d, _, _ := gate.CheckV2(ctx, permission.Request{Tool: "check", Action: permission.ActionRead, RelPath: "a.go"})
				if d != permission.Allow {
					return "denied", true
				}
				return "checked", false
			}},
		}, func() { cleaned.Store(true) }
	}
	// 劫持模型以核对发给子代理的 schema 中已剔除嵌套 task。
	deps.ResolveModel = func(_ context.Context, _ ModelRequest) (llm.LanguageModel, string, error) {
		return schemaSniffModel{inner: model, onSchemas: func(s []llm.ToolInfo) {
			for _, info := range s {
				seenToolNames = append(seenToolNames, info.Name)
			}
		}}, "m", nil
	}

	out, isErr := NewTool(deps).Run(permission.WithCallID(context.Background(), "call-clean"), map[string]any{"prompt": "verify"})
	if isErr || out != "ok" {
		t.Fatalf("unexpected result: out=%q isErr=%v", out, isErr)
	}
	if !cleaned.Load() {
		t.Fatal("ToolsetWithCleanup cleanup callback was not deferred/called")
	}
	for _, n := range seenToolNames {
		if n == "task" {
			t.Fatalf("nested task tool was not stripped: %v", seenToolNames)
		}
	}
	if len(audited) != 1 || audited[0].Tool != "check" || audited[0].Decision != permission.Allow {
		t.Fatalf("AuditPermission did not receive child decision: %+v", audited)
	}
	entries, err := os.ReadDir(sessionsDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("SessionsRoot=='' must not create child files: %v %v", entries, err)
	}
	// 额外确认工作目录下也不留任何 .jsonl 文件。
	if matches, _ := filepath.Glob(filepath.Join(deps.Base, "*.jsonl")); len(matches) != 0 {
		t.Fatalf("unexpected jsonl files in base: %v", matches)
	}
}

type schemaSniffModel struct {
	inner     llm.LanguageModel
	onSchemas func([]llm.ToolInfo)
}

func (s schemaSniffModel) Generate(ctx context.Context, sys string, schemas []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (llm.Result, error) {
	if s.onSchemas != nil {
		s.onSchemas(schemas)
	}
	return s.inner.Generate(ctx, sys, schemas, msgs, opts)
}

func (s schemaSniffModel) GenerateStream(ctx context.Context, sys string, schemas []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return s.inner.GenerateStream(ctx, sys, schemas, msgs, opts)
}

func TestTaskProgressFactoryConcurrentCallIDIsolationAndCancel(t *testing.T) {
	var mu sync.Mutex
	byCall := make(map[string][]string)
	summaries := make(map[string]RunSummary)

	deps := testDeps(nil)
	deps.ResolveModel = func(_ context.Context, req ModelRequest) (llm.LanguageModel, string, error) {
		return &fakeModel{results: []llm.Result{
			{ToolCalls: []llm.ToolCall{{ID: "sub-tool-" + req.CallID, Name: "echo", Input: map[string]any{"msg": req.CallID}}}},
			{Text: "done-" + req.CallID, Usage: llm.Usage{Input: 10, Output: 5, InputKnown: true, OutputKnown: true}},
		}}, "m-" + req.CallID, nil
	}
	deps.ProgressFactory = func(_ context.Context, callID string) Progress {
		return &callProgressRecorder{callID: callID, mu: &mu, byCall: byCall}
	}
	deps.OnResult = func(_ context.Context, s RunSummary) {
		mu.Lock()
		summaries[s.CallID] = s
		mu.Unlock()
	}

	tl := NewTool(deps)
	var wg sync.WaitGroup
	callIDs := []string{"call-A", "call-B", "call-C"}
	for _, cid := range callIDs {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			ctx := permission.WithCallID(context.Background(), id)
			out, isErr := tl.Run(ctx, map[string]any{"prompt": "task " + id})
			if isErr || out != "done-"+id {
				t.Errorf("%s failed: out=%q isErr=%v", id, out, isErr)
			}
		}(cid)
	}
	wg.Wait()

	for _, cid := range callIDs {
		evs := strings.Join(byCall[cid], ",")
		for _, want := range []string{"started", "turn:1", "tool:echo", "done:false"} {
			if !strings.Contains(evs, want) {
				t.Fatalf("call %s missing %q in %s", cid, want, evs)
			}
		}
		if s := summaries[cid]; s.CallID != cid || s.Turns != 2 || s.ToolCalls != 1 || s.Usage.Input != 10 {
			t.Fatalf("call %s summary mismatch: %+v", cid, s)
		}
	}

	// 取消路径必须触发 cleanup 与 OnResult(Interrupted=true)。
	var cancelCleaned atomic.Bool
	var cancelSummary RunSummary
	cancelDeps := testDeps(blockingModel{})
	cancelDeps.ToolsetWithCleanup = func(context.Context, *permission.Gate) ([]tools.Tool, func()) {
		return nil, func() { cancelCleaned.Store(true) }
	}
	cancelDeps.OnResult = func(_ context.Context, s RunSummary) { cancelSummary = s }
	ctx, cancel := context.WithCancel(permission.WithCallID(context.Background(), "call-cancel"))
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	if _, isErr := NewTool(cancelDeps).Run(ctx, map[string]any{"prompt": "wait"}); !isErr {
		t.Fatal("canceled task must return error")
	}
	if !cancelCleaned.Load() || !cancelSummary.Interrupted || cancelSummary.CallID != "call-cancel" {
		t.Fatalf("cancel cleanup=%v summary=%+v", cancelCleaned.Load(), cancelSummary)
	}
}

type callProgressRecorder struct {
	callID string
	mu     *sync.Mutex
	byCall map[string][]string
}

func (r *callProgressRecorder) record(ev string) {
	r.mu.Lock()
	r.byCall[r.callID] = append(r.byCall[r.callID], ev)
	r.mu.Unlock()
}
func (r *callProgressRecorder) Started(int, string)                       { r.record("started") }
func (r *callProgressRecorder) Turn(_ int, turn int)                      { r.record("turn:" + string(rune('0'+turn))) }
func (r *callProgressRecorder) Tool(_ int, name string, _ map[string]any) { r.record("tool:" + name) }
func (r *callProgressRecorder) Done(_ int, _ string, isErr, _ bool) {
	if isErr {
		r.record("done:true")
	} else {
		r.record("done:false")
	}
}
func (r *callProgressRecorder) Cancelled(int) { r.record("cancelled") }
