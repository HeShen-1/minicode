package sessions

import (
	"os"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

// permission_decision 事件(#28 权限审计):一次权限判定终局一行,jq 直读,
// 列拍平在顶层,与既有事件同一套约定;ts 由 Recorder 统一打点。
// asked 用指针列:false 也是数据(未问的自动决策是 auto 档决策的频率原料),
// 绝不能被 omitempty 吃掉。
func TestPermissionDecisionEventLine(t *testing.T) {
	root := t.TempDir()
	rec := New(root)
	rec.Open(Meta{Cwd: "/tmp/proj", StartedAt: ts, Profile: "default", Model: "m"}, "q")
	rec.PermissionDecision(PermissionDecision{
		Tool:     "run_command",
		Action:   "execute",
		Mode:     "default",
		Decision: "allow",
		Asked:    true,
		Answer:   "y",
		Reason:   "命令默认逐条确认(default 档)",
		Detail:   "ls -la",
	})
	rec.PermissionDecision(PermissionDecision{
		Tool:     "write_file",
		Action:   "write",
		Mode:     "plan",
		Decision: "deny",
		Asked:    false,
		Answer:   "-",
		Reason:   "plan 档只读:一切写操作直接拒绝,先出计划再动手",
		Detail:   "a.txt",
	})
	rec.Close()

	lines := readLines(t, rec.Path())
	if len(lines) != 3 {
		t.Fatalf("want 3 events (meta+2 audit), got %d", len(lines))
	}
	if lines[0]["type"] != "session_meta" {
		t.Fatalf("first event must be session_meta, got %v", lines[0]["type"])
	}
	ev := lines[1]
	if ev["type"] != "permission_decision" {
		t.Fatalf("second event must be permission_decision, got %v", ev["type"])
	}
	for k, want := range map[string]any{
		"tool":     "run_command",
		"action":   "execute",
		"mode":     "default",
		"decision": "allow",
		"asked":    true,
		"answer":   "y",
		"reason":   "命令默认逐条确认(default 档)",
		"detail":   "ls -la",
	} {
		if ev[k] != want {
			t.Fatalf("permission_decision.%s = %v, want %v (line: %v)", k, ev[k], want, ev)
		}
	}
	if _, ok := ev["ts"]; !ok {
		t.Fatalf("audit line must carry ts like every other event: %v", ev)
	}

	// asked=false 落列:false 是数据,不是空值
	ev2 := lines[2]
	if ev2["type"] != "permission_decision" || ev2["asked"] != false {
		t.Fatalf("asked=false must still be written as a column: %v", ev2)
	}
	if ev2["decision"] != "deny" || ev2["answer"] != "-" || ev2["mode"] != "plan" {
		t.Fatalf("deny line lost payload: %v", ev2)
	}
}

// 记录器未开会话(未提问/已失败)时 PermissionDecision 是安全 no-op:
// 审计是旁路,绝不拖垮调用方,也不得产生半截文件。
func TestPermissionDecisionWithoutOpenSessionIsNoop(t *testing.T) {
	root := t.TempDir()
	rec := New(root)
	rec.PermissionDecision(PermissionDecision{Tool: "t", Decision: "allow"}) // 未 Open:不得 panic
	if rec.Path() != "" {
		t.Fatalf("no session must stay closed, got %q", rec.Path())
	}

	// 已停用的记录器同样安全(Open 失败后)
	blocked := t.TempDir()
	if err := os.WriteFile(blocked+"/not-a-dir", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec2 := New(blocked + "/not-a-dir")
	rec2.Open(Meta{Cwd: "/tmp/proj", StartedAt: ts}, "q") // MkdirAll 必败 → failed
	rec2.PermissionDecision(PermissionDecision{Tool: "t", Decision: "allow"})
	rec2.Close()
	if rec2.Path() != "" {
		t.Fatalf("failed recorder must stay disabled, got %q", rec2.Path())
	}
}

// 审计事件对重放零贡献(#28 重放兼容):夹在消息流里的 permission_decision
// 行被 Replay/ReadPaths 原样跳过,resume 语义不变。
func TestReplaySkipsPermissionDecision(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"session_meta","ts":"2026-11-16T15:30:45+08:00","cwd":"/tmp/proj","started_at":"2026-11-16T15:30:45+08:00","profile":"default","model":"glm-5.3-flash"}`,
		`{"type":"message","ts":"2026-11-16T15:30:46+08:00","message":{"role":"user","blocks":[{"type":"text","text":"sample.txt 里有什么?"}]}}`,
		`{"type":"message","ts":"2026-11-16T15:30:47+08:00","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"call_1","name":"read_file","input":{"path":"sample.txt"}}]}}`,
		`{"type":"permission_decision","ts":"2026-11-16T15:30:47+08:00","tool":"read_file","action":"read","mode":"default","decision":"allow","asked":false,"answer":"-","reason":"读操作默认放行","detail":"sample.txt"}`,
		`{"type":"permission_decision","ts":"2026-11-16T15:30:48+08:00","tool":"run_command","action":"execute","mode":"default","decision":"deny","asked":true,"answer":"N","reason":"命令默认逐条确认(default 档)","detail":"sudo rm -rf /tmp/x"}`,
		`{"type":"message","ts":"2026-11-16T15:30:49+08:00","message":{"role":"assistant","blocks":[{"type":"text","text":"内容是 hello"}]}}`,
	}, "\n") + "\n"

	got, err := Replay(strings.NewReader(stream))
	if err != nil {
		t.Fatalf("Replay must skip audit lines, got error: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("audit lines must contribute nothing to history, got %d messages", len(got))
	}
	if got[0].Role != "user" || got[2].Role != "assistant" {
		t.Fatalf("history must be exactly the 3 IR messages, got %+v", got)
	}

	// ReadPaths 走同一重放:审计行不得干扰 read-before-edit 状态重建
	reads, err := ReadPaths(strings.NewReader(stream))
	if err != nil {
		t.Fatalf("ReadPaths: %v", err)
	}
	if !reads["sample.txt"] || len(reads) != 1 {
		t.Fatalf("ReadPaths must survive audit lines, got %v", reads)
	}
}

// 旧会话文件 resume 不受影响(#28):真实写路径造的会话(带审计行)重放后
// 历史与不带审计行时逐条一致,末尾照挂过时提示。
func TestResumeUnaffectedByAuditEvents(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	q := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "把 sample.txt 复制一份"}}}
	answer := llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "已复制"}}}

	// 同一对话,写两份会话:一份夹审计行,一份不夹
	write := func(withAudit bool) string {
		t.Helper()
		rec := New(root)
		rec.Open(Meta{Cwd: cwd, StartedAt: ts, Profile: "default", Model: "glm-5.3-flash"}, "把 sample.txt 复制一份")
		rec.Message(q)
		if withAudit {
			rec.PermissionDecision(PermissionDecision{Tool: "write_file", Action: "write", Mode: "work", Decision: "allow", Asked: false, Answer: "-", Reason: "文件操作在工作目录内,自动放行", Detail: "copy.txt"})
		}
		rec.Message(answer)
		rec.Close()
		if rec.Path() == "" {
			t.Fatal("recorder did not open a session file")
		}
		return strings.TrimSuffix(baseName(rec.Path()), ".jsonl")
	}
	plainID := write(false)
	auditID := write(true)

	plain, err := Resume(root, cwd, plainID)
	if err != nil {
		t.Fatalf("Resume(plain): %v", err)
	}
	audit, err := Resume(root, cwd, auditID)
	if err != nil {
		t.Fatalf("Resume(with audit lines): %v", err)
	}
	if !equalMsgs(plain, audit) {
		t.Fatalf("audit lines must not change rebuilt history:\nplain %+v\naudit %+v", plain, audit)
	}
	if last := audit[len(audit)-1]; last.Blocks[0].Text != StaleHintText {
		t.Fatalf("stale hint must still be appended, got %+v", last)
	}
}

// baseName/equalMsgs 本文件局部测试辅助(避免动共享测试文件,给并行落票让路)。
func baseName(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func equalMsgs(a, b []llm.Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Role != b[i].Role || len(a[i].Blocks) != len(b[i].Blocks) {
			return false
		}
		for j := range a[i].Blocks {
			if a[i].Blocks[j].Type != b[i].Blocks[j].Type || a[i].Blocks[j].Text != b[i].Blocks[j].Text {
				return false
			}
		}
	}
	return true
}

func TestUndoAuditRoundTripExportAndReplaySafety(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	rec := New(root)
	rec.OpenAudited(Meta{Cwd: cwd, StartedAt: ts, Model: "test"})
	id := auditID(rec.Path())
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "edit file"}}})
	rec.UndoAudit(UndoAuditEvent{
		AuditPosition: AuditPosition{SessionID: id, UserTurn: 1},
		TargetTurn:    1,
		Outcome:       "conflict",
		Conflicts:     []string{"a.txt (modified externally)"},
		HadCommands:   false,
		FinishedAt:    ts,
	})
	rec.UndoAudit(UndoAuditEvent{
		AuditPosition: AuditPosition{SessionID: id, UserTurn: 2},
		TargetTurn:    1,
		Outcome:       "ok",
		Restored:      []string{"a.txt"},
		Removed:       []string{"new.txt"},
		HadCommands:   true,
		FinishedAt:    ts,
	})
	rec.Close()

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	report, err := ReadAudit(f, id, 0)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	if len(report.Undos) != 2 || report.Undos[0].Outcome != "conflict" || report.Undos[1].Outcome != "ok" || !report.Undos[1].HadCommands {
		t.Fatalf("unexpected Undos: %+v", report.Undos)
	}

	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	turn2, err := ReadAudit(f, id, 2)
	if err != nil || len(turn2.Undos) != 1 || turn2.Undos[0].Outcome != "ok" {
		t.Fatalf("ReadAudit(turn=2) Undos = %+v, err=%v", turn2.Undos, err)
	}

	var exported strings.Builder
	if err := ExportRedacted(&exported, report); err != nil {
		t.Fatalf("ExportRedacted: %v", err)
	}
	for _, want := range []string{`"undos"`, `"conflict"`, `"a.txt"`, `"new.txt"`, `"had_commands": true`} {
		if !strings.Contains(exported.String(), want) {
			t.Fatalf("ExportRedacted missing %q:\n%s", want, exported.String())
		}
	}

	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	msgs, err := Replay(f)
	if err != nil || len(msgs) != 1 || msgs[0].Blocks[0].Text != "edit file" {
		t.Fatalf("audit_undo must not affect Replay: msgs=%+v err=%v", msgs, err)
	}
}

func TestUndoAuditSanitizesControlCharsAndInvalidatesReplayReadPaths(t *testing.T) {
	// 1) ExportRedacted 与 Recorder.UndoAudit 剥离 ANSI 转义序列与换行/控制字符。
	var exported strings.Builder
	dirtyReport := AuditReport{
		Version:   auditVersion,
		SessionID: "sess-dirty",
		Undos: []UndoAuditEvent{
			{
				AuditPosition: AuditPosition{SessionID: "sess-dirty", UserTurn: 1},
				TargetTurn:    1,
				Outcome:       "ok\x1b[31m\nspoof",
				Restored:      []string{"dir/\x1b]0;title\x07evil\r\n.txt", "/home/alice/secret/file.txt", `C:\Users\alice\secret.txt`, "safe/ok.txt"},
				Removed:       []string{"new\x1b[2J.txt"},
				Conflicts: []string{
					"/home/alice/a.txt (open /home/alice/secret: permission denied)",
					"foo (/home/alice/nested-secret) (modified externally)",
					"a.txt (modified externally)",
					"raw os error with secret-token",
				},
				FinishedAt: ts,
			},
			{
				AuditPosition: AuditPosition{SessionID: "sess-dirty", UserTurn: 2},
				TargetTurn:    2,
				Outcome:       "unknown-outcome-value",
				FinishedAt:    ts,
			},
		},
	}
	if err := ExportRedacted(&exported, dirtyReport); err != nil {
		t.Fatalf("ExportRedacted: %v", err)
	}
	out := exported.String()
	for _, forbidden := range []string{"\x1b", "\x07", `\u001b`, `\nspoof`, `\r\n`, "/home/alice", "nested-secret", `C:\\Users\\alice`, "permission denied", "secret-token", "unknown-outcome-value"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("ExportRedacted leaked forbidden/unredacted content %q:\n%s", forbidden, out)
		}
	}
	for _, want := range []string{`"outcome": "[redacted]"`, `"safe/ok.txt"`, `"a.txt (modified externally)"`, `"[redacted]"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("ExportRedacted missing expected value %q:\n%s", want, out)
		}
	}

	// 2) ReplayWithDiagnostics.ReadPaths 移除被 audit_undo 回滚过的路径，但保留回滚后重新 read_file 的路径。
	root, cwd := t.TempDir(), "/tmp/proj-undo"
	rec := New(root)
	rec.OpenAudited(Meta{Cwd: cwd, StartedAt: ts, Model: "test"})
	id := auditID(rec.Path())
	rec.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockToolCall, ID: "r-a", Name: "read_file", Input: map[string]any{"path": "./a.txt"}},
		{Type: llm.BlockToolCall, ID: "r-b", Name: "read_file", Input: map[string]any{"path": "b.txt"}},
		{Type: llm.BlockToolCall, ID: "r-c", Name: "read_file", Input: map[string]any{"path": "c.txt"}},
	}})
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{
		{Type: llm.BlockToolResult, ID: "r-a", Text: "ok"},
		{Type: llm.BlockToolResult, ID: "r-b", Text: "ok"},
		{Type: llm.BlockToolResult, ID: "r-c", Text: "ok"},
	}})
	rec.UndoAudit(UndoAuditEvent{
		AuditPosition: AuditPosition{SessionID: id, UserTurn: 1},
		TargetTurn:    1,
		Outcome:       "ok",
		Restored:      []string{"a.txt"},
		Removed:       []string{"b.txt"},
		FinishedAt:    ts,
	})
	// b.txt 在 undo 后重新读取，应当恢复有效；a.txt 未重读，必须被移除；c.txt 未被 undo，保持有效。
	rec.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockToolCall, ID: "r-b2", Name: "read_file", Input: map[string]any{"path": "b.txt"}},
	}})
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{
		{Type: llm.BlockToolResult, ID: "r-b2", Text: "ok"},
	}})
	rec.Close()

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	state, err := ReplayWithDiagnostics(f)
	if err != nil {
		t.Fatalf("ReplayWithDiagnostics: %v", err)
	}
	reads := state.ReadPaths()
	if reads["./a.txt"] || reads["a.txt"] {
		t.Fatalf("ReadPaths resurrected undone file a.txt: %v", reads)
	}
	if !reads["b.txt"] || !reads["c.txt"] {
		t.Fatalf("ReadPaths should keep re-read b.txt and untouched c.txt, got %v", reads)
	}
}

func TestSubagentAuditRoundTripAndExportRedaction(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	rec := New(root)
	rec.OpenAudited(Meta{Cwd: cwd, StartedAt: ts, Model: "main-model"})
	id := auditID(rec.Path())

	in1, out1 := 100, 20
	in2, out2 := 60, 15
	rec.RequestAudit(RequestAuditEvent{
		AuditPosition:      AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 1},
		CallKind:           UsageMain,
		Model:              "main-model",
		RedactedEndpoint:   "https://api.example.test/v1",
		InstructionSources: []string{"AGENTS.md"},
		CaptureMode:        CaptureSummary,
	})
	rec.RequestAudit(RequestAuditEvent{
		AuditPosition:      AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 2},
		CallKind:           UsageSubagent,
		SubagentCallID:     "call_task-1:a.b",
		Model:              "sub-model",
		RedactedEndpoint:   "https://sub.example.test/v1",
		InstructionSources: []string{"subagent"},
		CaptureMode:        CaptureSummary,
	})
	rec.UsageAudit(UsageAuditEvent{
		AuditPosition:  AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 2},
		CallKind:       UsageSubagent,
		SubagentCallID: "call_task-1:a.b",
		Model:          "sub-model",
		Input:          &in1,
		Output:         &out1,
		Cost:           UsageCost{Status: CostUnknown},
		Outcome:        UsageOK,
	})
	rec.UsageAudit(UsageAuditEvent{
		AuditPosition:  AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 3},
		CallKind:       UsageSubagent,
		SubagentCallID: "call_task-1:a.b",
		Model:          "sub-model",
		Input:          &in2,
		Output:         &out2,
		Cost:           UsageCost{Status: CostUnknown},
		Outcome:        UsageOK,
	})
	rec.Close()

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	report, err := ReadAudit(f, id, 1)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	if len(report.Requests) != 2 || report.Requests[1].CallKind != UsageSubagent || report.Requests[1].SubagentCallID != "call_task-1:a.b" {
		t.Fatalf("unexpected subagent requests: %+v", report.Requests)
	}
	if len(report.Usage) != 2 || report.Usage[0].SubagentCallID != "call_task-1:a.b" {
		t.Fatalf("unexpected subagent usage: %+v", report.Usage)
	}
	if len(report.UsageByKind) != 1 || report.UsageByKind[0].CallKind != UsageSubagent || report.UsageByKind[0].Calls != 2 || *report.UsageByKind[0].Input != 160 {
		t.Fatalf("unexpected UsageByKind: %+v", report.UsageByKind)
	}

	// 校验 ExportRedacted 对合法值放行、对恶意 CallKind / SubagentCallID 一律收敛为 "[redacted]" 且不改写入参。
	dirty := report
	dirty.Requests = append(append([]RequestAuditEvent(nil), report.Requests...),
		RequestAuditEvent{CallKind: "evil\x1b[31m\nkind", SubagentCallID: "../secret/id"},
		RequestAuditEvent{CallKind: UsageSubagent, SubagentCallID: "bad id with space"},
		RequestAuditEvent{CallKind: UsageSubagent, SubagentCallID: "bad\x1b[31mid"},
	)
	dirty.Usage = append(append([]UsageAuditEvent(nil), report.Usage...),
		UsageAuditEvent{CallKind: "bogus", SubagentCallID: `win\path`},
		UsageAuditEvent{CallKind: UsageSubagent, SubagentCallID: strings.Repeat("a", 129)},
	)
	dirty.Tools = []ToolAuditEvent{
		{AuditPosition: AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 1}, CallID: "call_ok_1", ToolName: "task", TerminalStatus: ToolOK},
		{AuditPosition: AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 1}, CallID: "../evil\x1b[31m\nid", ToolName: "task", TerminalStatus: ToolOK},
		{AuditPosition: AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 1}, CallID: "bad call id", ToolName: "task", TerminalStatus: ToolOK},
	}
	dirty.Compactions = []CompactionAuditEvent{
		{
			AuditPosition:           AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 2, Attempt: 1},
			TriggerReason:           "overflow",
			PreservedToolCallGroups: [][]string{{"call_ok_2", "../secret/group"}, {"bad\x1b[31m group"}},
			SummaryStatus:           "ok",
		},
	}
	var exported strings.Builder
	if err := ExportRedacted(&exported, dirty); err != nil {
		t.Fatalf("ExportRedacted: %v", err)
	}
	out := exported.String()
	for _, forbidden := range []string{"evil", "../secret", "bad id with space", "bad call id", "bad\x1b[31m group", "\x1b", `win\\path`, "bogus", strings.Repeat("a", 129)} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("ExportRedacted leaked malicious field %q:\n%s", forbidden, out)
		}
	}
	for _, want := range []string{`"call_kind": "subagent"`, `"subagent_call_id": "call_task-1:a.b"`, `"call_id": "call_ok_1"`, `"call_ok_2"`, `"call_id": "[redacted]"`, `"call_kind": "[redacted]"`, `"subagent_call_id": "[redacted]"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("ExportRedacted missing %q:\n%s", want, out)
		}
	}
	// 入参不得被就地篡改。
	if dirty.Requests[2].SubagentCallID != "../secret/id" || dirty.Usage[2].CallKind != "bogus" ||
		dirty.Tools[1].CallID != "../evil\x1b[31m\nid" || dirty.Compactions[0].PreservedToolCallGroups[0][1] != "../secret/group" {
		t.Fatalf("ExportRedacted mutated caller report")
	}
}

func TestReadInvalidatedAndSubagentPermissionAttribution(t *testing.T) {
	root, cwd := t.TempDir(), "/tmp/proj-sub-inv"
	rec := New(root)
	rec.OpenAudited(Meta{Cwd: cwd, StartedAt: ts, Model: "m"})
	// 场景 1：先 read_file a.txt，再触发子代理权限判定与 read_invalidated a.txt。
	rec.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockToolCall, ID: "r-a", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
		{Type: llm.BlockToolCall, ID: "r-b", Name: "read_file", Input: map[string]any{"path": "b.txt"}},
	}})
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{
		{Type: llm.BlockToolResult, ID: "r-a", Text: "ok"},
		{Type: llm.BlockToolResult, ID: "r-b", Text: "ok"},
	}})
	// 同批 read_file c.txt + task 写 c.txt，read_invalidated 落盘在 tool_result 之前。
	rec.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockToolCall, ID: "r-c", Name: "read_file", Input: map[string]any{"path": "c.txt"}},
		{Type: llm.BlockToolCall, ID: "t-1", Name: "task", Input: map[string]any{"prompt": "edit a and c"}},
	}})
	rec.PermissionDecision(PermissionDecision{
		SubagentCallID: "t-1",
		Tool:           "write_file",
		Action:         "write",
		Mode:           "yolo",
		Decision:       "allow",
		Answer:         "-",
	})
	rec.ReadInvalidated("a.txt")
	rec.ReadInvalidated("c.txt")
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{
		{Type: llm.BlockToolResult, ID: "r-c", Text: "ok"},
		{Type: llm.BlockToolResult, ID: "t-1", Text: "done"},
	}})
	// 后续重读 a.txt 应重新恢复授权；c.txt 未重读保持失效；b.txt 未受影响。
	rec.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockToolCall, ID: "r-a2", Name: "read_file", Input: map[string]any{"path": "a.txt"}},
	}})
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{
		{Type: llm.BlockToolResult, ID: "r-a2", Text: "ok"},
	}})
	rec.Close()

	raw, err := os.ReadFile(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"subagent_call_id":"t-1"`) {
		t.Fatalf("permission_decision missing subagent_call_id attribution:\n%s", raw)
	}

	f, err := os.Open(rec.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	state, err := ReplayWithDiagnostics(f)
	if err != nil {
		t.Fatalf("ReplayWithDiagnostics: %v", err)
	}
	reads := state.ReadPaths()
	if !reads["a.txt"] || !reads["b.txt"] || reads["c.txt"] {
		t.Fatalf("unexpected ReadPaths after read_invalidated: %v", reads)
	}
	resolved := state.ResolveReadPaths(func(p string) (string, error) {
		return "/abs/" + p, nil
	})
	if !resolved["/abs/a.txt"] || !resolved["/abs/b.txt"] || resolved["/abs/c.txt"] {
		t.Fatalf("unexpected ResolveReadPaths after read_invalidated: %v", resolved)
	}

	// 验证 restore（如悬空 tool_call 裁剪）后仍保留此前 read_invalidated 边界，不复活旧读授权。
	rec2 := New(root)
	rec2.OpenAudited(Meta{Cwd: cwd, StartedAt: ts, Model: "m"})
	m1 := llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockToolCall, ID: "r1", Name: "read_file", Input: map[string]any{"path": "d.txt"}}}}
	m2 := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockToolResult, ID: "r1", Text: "ok"}}}
	rec2.Message(m1)
	rec2.Message(m2)
	rec2.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockToolCall, ID: "t-hang", Name: "task", Input: map[string]any{"prompt": "edit d"}}}})
	rec2.ReadInvalidated("d.txt")
	rec2.Restore([]llm.Message{m1, m2}, 1, 0, 0, 0, 0)
	rec2.Close()
	f2, err := os.Open(rec2.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	st2, err := ReplayWithDiagnostics(f2)
	if err != nil {
		t.Fatalf("ReplayWithDiagnostics(restore): %v", err)
	}
	if st2.ReadPaths()["d.txt"] {
		t.Fatalf("restore resurrected read_invalidated path d.txt: %v", st2.ReadPaths())
	}
}
