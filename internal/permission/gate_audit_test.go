package permission

import (
	"testing"
)

// newAuditGate 构造带审计 sink 的门,返回事件收集器(测试辅助)。
func newAuditGate(mode Mode, rules Rules, ask AskFunc, persist func([]string) error) (*Gate, func() []PermissionAudit) {
	var got []PermissionAudit
	g := NewGate(mode, rules, ask, persist)
	g.SetAudit(func(a PermissionAudit) { got = append(got, a) })
	return g, func() []PermissionAudit { return got }
}

// 读操作自动放行也要留痕(#28 审计):auto-allow 事件 asked=false、answer="-"。
// 只读工具的每次自动放行都是未来 auto 档决策的频率数据。
func TestAuditReadAutoAllow(t *testing.T) {
	g, events := newAuditGate(ModeDefault, Rules{}, nil, nil)
	req := Request{Tool: "read_file", Action: ActionRead, AbsPath: "/w/a.go", RelPath: "a.go"}
	d, reason := g.Check(req)
	if d != Allow {
		t.Fatalf("read 应自动放行, got %s", d)
	}
	evs := events()
	if len(evs) != 1 {
		t.Fatalf("一次 Check 终局应恰好一条审计事件, got %d: %+v", len(evs), evs)
	}
	ev := evs[0]
	if ev.Tool != "read_file" || ev.Action != ActionRead || ev.Mode != ModeDefault {
		t.Fatalf("审计事件缺请求与档位上下文: %+v", ev)
	}
	if ev.Decision != Allow || ev.Asked || ev.Answer != "-" {
		t.Fatalf("auto-allow 应为 allow/未问/answer=-: %+v", ev)
	}
	if ev.Reason != reason || ev.Reason == "" {
		t.Fatalf("审计 reason 必须与 Check 返回的决策原因一致: %+v vs %q", ev, reason)
	}
	if ev.Detail != "/w/a.go" {
		t.Fatalf("detail 应为路径摘要, got %q", ev.Detail)
	}
}

// plan 档文件写直接拒:终局 deny 事件,未问、answer="-"(拒绝原因分布的原料)。
func TestAuditPlanWriteDeny(t *testing.T) {
	g, events := newAuditGate(ModePlan, Rules{}, nil, nil)
	req := Request{Tool: "write_file", Action: ActionWrite, AbsPath: "/w/a.txt", RelPath: "a.txt"}
	d, reason := g.Check(req)
	if d != Deny {
		t.Fatalf("plan 档写文件应直接拒, got %s", d)
	}
	evs := events()
	if len(evs) != 1 {
		t.Fatalf("deny 终局应恰好一条审计事件, got %d", len(evs))
	}
	ev := evs[0]
	if ev.Decision != Deny || ev.Asked || ev.Answer != "-" {
		t.Fatalf("plan 写拒绝应为 deny/未问/answer=-: %+v", ev)
	}
	if ev.Mode != ModePlan || ev.Tool != "write_file" || ev.Action != ActionWrite {
		t.Fatalf("审计事件缺上下文: %+v", ev)
	}
	if ev.Reason != reason {
		t.Fatalf("审计 reason 必须与 Check 返回原因一致: %+v vs %q", ev, reason)
	}
	if ev.Detail != "/w/a.txt" {
		t.Fatalf("detail 应为路径摘要, got %q", ev.Detail)
	}
}

// Ask 决策不即时上报:终局等问询端落地(Prompt)——一次判定恰好一条事件,
// 而不是"问了"加"答了"两条。问询端为 nil(非交互 fail-safe)= 拒绝终局,
// 未问、answer="-"。
func TestAuditAskDefersToPrompt(t *testing.T) {
	g, events := newAuditGate(ModeDefault, Rules{}, nil, nil) // ask=nil:不会真问
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "ls -la"}
	if d, _ := g.Check(req); d != Ask {
		t.Fatalf("default 档命令应问, got %s", d)
	}
	if evs := events(); len(evs) != 0 {
		t.Fatalf("Ask 决策在问询落地前不得上报, got %+v", evs)
	}
	reason := "命令默认逐条确认(default 档)"
	if g.Prompt(req, reason) {
		t.Fatalf("ask=nil 应 fail-safe 拒绝")
	}
	evs := events()
	if len(evs) != 1 {
		t.Fatalf("非交互 fail-safe 拒绝应恰好一条终局事件, got %d", len(evs))
	}
	ev := evs[0]
	if ev.Decision != Deny || ev.Asked || ev.Answer != "-" {
		t.Fatalf("非交互拒绝应为 deny/未问/answer=-: %+v", ev)
	}
	if ev.Reason != reason || ev.Detail != "ls -la" || ev.Mode != ModeDefault {
		t.Fatalf("终局事件上下文不全: %+v", ev)
	}
}

// default 档人工答复(#28 验收):y 记 allow/asked/answer=y,N 记
// deny/asked/answer=N;reason 与问询时展示给用户的原因一致。
func TestAuditDefaultAskYN(t *testing.T) {
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "go test ./..."}

	g, events := newAuditGate(ModeDefault, Rules{}, func(Request, string) (bool, bool) {
		return true, false // y:一次放行
	}, nil)
	_, reason := g.Check(req)
	if !g.Prompt(req, reason) {
		t.Fatalf("y 应放行")
	}
	evs := events()
	if len(evs) != 1 {
		t.Fatalf("y 终局应恰好一条事件, got %d: %+v", len(evs), evs)
	}
	ev := evs[0]
	if ev.Decision != Allow || !ev.Asked || ev.Answer != "y" {
		t.Fatalf("y 应记 allow/asked/answer=y: %+v", ev)
	}
	if ev.Reason != reason || ev.Detail != "go test ./..." || ev.Mode != ModeDefault {
		t.Fatalf("y 事件上下文不全: %+v", ev)
	}

	g2, events2 := newAuditGate(ModeDefault, Rules{}, func(Request, string) (bool, bool) {
		return false, false // N:拒绝
	}, nil)
	_, reason2 := g2.Check(req)
	if g2.Prompt(req, reason2) {
		t.Fatalf("N 应拒绝")
	}
	evs2 := events2()
	if len(evs2) != 1 {
		t.Fatalf("N 终局应恰好一条事件, got %d: %+v", len(evs2), evs2)
	}
	ev2 := evs2[0]
	if ev2.Decision != Deny || !ev2.Asked || ev2.Answer != "N" {
		t.Fatalf("N 应记 deny/asked/answer=N: %+v", ev2)
	}
	if ev2.Reason != reason2 {
		t.Fatalf("N 事件 reason 必须与问询原因一致: %+v vs %q", ev2, reason2)
	}
}
