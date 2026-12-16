package permission

import (
	"errors"
	"strings"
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
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "go build"}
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
	if ev.Reason != reason || ev.Detail != "go build" || ev.Mode != ModeDefault {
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

// answer=a 且切段持久化成功(#28):reason 必须带上持久化标记——审计行直接
// 看得出"这次批准落了项目配置"。
func TestAuditAlwaysReflectsPersistence(t *testing.T) {
	// work 档:default 档的 a 只落会话 grant、不持久化,留痕场景要用会写盘的档位
	g, events := newAuditGate(ModeWork, Rules{}, func(Request, string) (bool, bool) {
		return true, true
	}, func([]string) error { return nil })
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "go test ./..."}
	if !g.Prompt(req, "命令默认逐条确认(default 档)") {
		t.Fatalf("a 应放行")
	}
	evs := events()
	if len(evs) != 1 {
		t.Fatalf("a 终局应恰好一条事件, got %d: %+v", len(evs), evs)
	}
	ev := evs[0]
	if ev.Decision != Allow || !ev.Asked || ev.Answer != "a" {
		t.Fatalf("a 应记 allow/asked/answer=a: %+v", ev)
	}
	if !strings.Contains(ev.Reason, "持久化") {
		t.Fatalf("持久化成功的 a 必须在 reason 里留痕: %+v", ev)
	}
}

// a 但规则没落配置:切分失败(切不动的命令不写配置)与持久化失败都只本次放行,
// reason 不带持久化标记——审计不虚报。
func TestAuditAlwaysWithoutPersistencePlain(t *testing.T) {
	// 切分失败:a 放行但无从持久化
	g, events := newAuditGate(ModeDefault, Rules{}, func(Request, string) (bool, bool) {
		return true, true
	}, func([]string) error { return nil })
	req := Request{Tool: "run_command", Action: ActionExecute, Command: `echo "未闭合`}
	if !g.Prompt(req, "命令切分失败,整条降级为人工确认") {
		t.Fatalf("切分失败的 a 应放行")
	}
	ev := events()[0]
	if ev.Answer != "a" || strings.Contains(ev.Reason, "持久化") {
		t.Fatalf("切分失败的 a 不得报持久化: %+v", ev)
	}
	if ev.Detail != `echo "未闭合` {
		t.Fatalf("detail 应保留切分失败命令原文: %+v", ev)
	}

	// 持久化写盘失败:放行不回滚,审计也不得虚报落盘
	g2, events2 := newAuditGate(ModeDefault, Rules{}, func(Request, string) (bool, bool) {
		return true, true
	}, func([]string) error { return errors.New("disk on fire") })
	ok := Request{Tool: "run_command", Action: ActionExecute, Command: "go vet"}
	if !g2.Prompt(ok, "问询") {
		t.Fatalf("持久化失败不得推翻放行")
	}
	if ev2 := events2()[0]; ev2.Answer != "a" || strings.Contains(ev2.Reason, "持久化") {
		t.Fatalf("持久化失败的 a 不得报持久化: %+v", ev2)
	}
}

// 会话 grant 提升(#28):同调用第二次 Check 的自动放行也留痕——asked=false、
// answer="-",这是"批准过什么在多跑了几次"的频率数据。
func TestAuditGrantPromotionAutoAllow(t *testing.T) {
	g, events := newAuditGate(ModeDefault, Rules{}, func(Request, string) (bool, bool) {
		return true, true
	}, nil)
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "go build ./..."}
	if d, _ := g.Check(req); d != Ask {
		t.Fatalf("首次应问, got %s", d)
	}
	if !g.Prompt(req, "问询") {
		t.Fatalf("a 应放行")
	}
	if d, reason := g.Check(req); d != Allow {
		t.Fatalf("grant 后应放行, got %s(%s)", d, reason)
	}
	evs := events()
	if len(evs) != 2 {
		t.Fatalf("a 落地 + grant 提升应恰好两条事件, got %d: %+v", len(evs), evs)
	}
	promoted := evs[1]
	if promoted.Decision != Allow || promoted.Asked || promoted.Answer != "-" {
		t.Fatalf("grant 提升应记 allow/未问/answer=-: %+v", promoted)
	}
	if promoted.Reason != "本会话已人工放行过相同调用" {
		t.Fatalf("grant 提升 reason 应指明来源: %+v", promoted)
	}
}

// 切分失败降级的全链路(#28):切不动 → 降级为问 → 人工 y → 终局事件的
// reason 带着降级原因,拒绝原因分布才统计得到"切分失败"这一类。
func TestAuditSplitFailureDemotionRecorded(t *testing.T) {
	g, events := newAuditGate(ModeDefault, Rules{}, func(Request, string) (bool, bool) {
		return true, false
	}, nil)
	req := Request{Tool: "run_command", Action: ActionExecute, Command: `echo "未闭合`}
	d, reason := g.Check(req)
	if d != Ask || !strings.Contains(reason, "切分失败") {
		t.Fatalf("切分失败应降级为问, got %s(%s)", d, reason)
	}
	if !g.Prompt(req, reason) {
		t.Fatalf("y 应放行")
	}
	ev := events()[0]
	if ev.Decision != Allow || ev.Answer != "y" || ev.Reason != reason {
		t.Fatalf("切分失败降级的终局应保留降级原因: %+v vs %q", ev, reason)
	}
}

// detail ≤80 rune(#28):超长命令截断到 80 rune,审计行不变成日志灾难。
func TestAuditDetailTruncatedTo80Runes(t *testing.T) {
	g, events := newAuditGate(ModeYolo, Rules{}, nil, nil)
	long := strings.Repeat("命", 200)
	req := Request{Tool: "run_command", Action: ActionExecute, Command: long}
	if d, _ := g.Check(req); d != Allow {
		t.Fatalf("yolo 应自动放行, got %s", d)
	}
	ev := events()[0]
	if got := []rune(ev.Detail); len(got) != 80 {
		t.Fatalf("detail 必须截到 80 rune, got %d", len(got))
	}
}

// nil sink = 逐字节旧行为(#28 硬约束):不装审计,决策、问询、grant、
// 持久化全部照旧,绝不 panic。
func TestAuditNilSinkUnchanged(t *testing.T) {
	var persisted [][]string
	asked := 0
	g := NewGate(ModeWork, Rules{}, func(Request, string) (bool, bool) {
		asked++
		return true, true
	}, func(rules []string) error {
		persisted = append(persisted, rules)
		return nil
	})
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "go test ./..."}

	if d, _ := g.Check(req); d != Ask {
		t.Fatalf("首次应问, got %s", d)
	}
	if !g.Prompt(req, "问询") {
		t.Fatalf("a 应放行")
	}
	if asked != 1 {
		t.Fatalf("问询次数不得变, got %d", asked)
	}
	if len(persisted) != 1 {
		t.Fatalf("持久化不得变, got %v", persisted)
	}
	if d, _ := g.Check(req); d != Allow {
		t.Fatalf("grant 提升照旧, got %s", d)
	}
	if d, _ := g.Check(Request{Tool: "read_file", Action: ActionRead, AbsPath: "/w/x", RelPath: "x"}); d != Allow {
		t.Fatalf("读放行照旧, got %s", d)
	}
	// nil 门同样不得 panic(SetAudit/Check/Prompt 全链路)
	var nilGate *Gate
	nilGate.SetAudit(func(PermissionAudit) {})
	if d, _ := nilGate.Check(req); d != Deny {
		t.Fatalf("nil 门 fail-safe 照旧, got %s", d)
	}
}
