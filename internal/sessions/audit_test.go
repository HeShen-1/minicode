package sessions

import (
	"os"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/llm"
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
