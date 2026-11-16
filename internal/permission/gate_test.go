package permission

import (
	"errors"
	"reflect"
	"testing"
)

// Gate = Decide 纯函数 + 会话 grant + 命令规则持久化。行为契约:
// grant 只把 Ask 提升为 Allow(Deny 永不被覆盖);黑名单不落授权(恒问);
// 命令 always → 持久化各段为前缀规则;文件 always → 仅会话(#14 故事 10)。
func TestGateCheckWithSessionGrant(t *testing.T) {
	asked := 0
	g := NewGate(ModeDefault, Rules{}, func(Request, string) (bool, bool) {
		asked++
		return true, true // 第一次问,人选"总是允许"
	}, nil)

	req := Request{Tool: "run_command", Action: ActionExecute, Command: "go test ./..."}
	if d, _ := g.Check(req); d != Ask {
		t.Fatalf("首次应问, got %s", d)
	}
	if !g.Prompt(req, "测试") {
		t.Fatalf("Prompt 应放行")
	}
	if d, reason := g.Check(req); d != Allow {
		t.Fatalf("人工 grant 后相同调用应放行, got %s(%s)", d, reason)
	}
	if asked != 1 {
		t.Fatalf("grant 后不应再问, 问了 %d 次", asked)
	}
	// 不同命令不受影响
	other := Request{Tool: "run_command", Action: ActionExecute, Command: "go build"}
	if d, _ := g.Check(other); d != Ask {
		t.Fatalf("其他命令仍应问, got %s", d)
	}
}

// 文件写入的 always 只落会话 grant,不触发持久化(#14:文件批准关会话即失效)。
func TestGateFileGrantSessionOnly(t *testing.T) {
	var persisted [][]string
	g := NewGate(ModeWork, Rules{AllowCommands: []string{"go"}}, func(Request, string) (bool, bool) {
		return true, true
	}, func(rules []string) error {
		persisted = append(persisted, rules)
		return nil
	})
	req := Request{Tool: "write_file", Action: ActionWrite, AbsPath: "/w/a.txt", RelPath: "a.txt"}
	// work 档写文件本来 allow,不问;强行 grant 后也仍 allow,且不落持久化
	g.grant(req)
	if d, _ := g.Check(req); d != Allow {
		t.Fatalf("grant 后应放行, got %s", d)
	}
	if len(persisted) != 0 {
		t.Fatalf("文件 grant 不得持久化, got %v", persisted)
	}
}

// 黑名单命令:人工放行只对本次有效,不落会话 grant,更不落持久化(恒问)。
func TestGateBlacklistNotGrantable(t *testing.T) {
	var persisted [][]string
	g := NewGate(ModeYolo, Rules{}, func(Request, string) (bool, bool) {
		return true, true
	}, func(rules []string) error {
		persisted = append(persisted, rules)
		return nil
	})
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "sudo rm -rf /tmp/x"}
	if !g.Prompt(req, "测试") {
		t.Fatalf("人工本次放行应生效")
	}
	if d, reason := g.Check(req); d != Ask {
		t.Fatalf("黑名单 grant 不了,下次仍应问, got %s(%s)", d, reason)
	}
	if len(persisted) != 0 {
		t.Fatalf("黑名单不得持久化进 allow 规则, got %v", persisted)
	}
}

// 命令 always → 切段后逐段持久化为前缀规则;黑名单段与重定向段不写进配置。
func TestGatePersistCommandSegments(t *testing.T) {
	var got [][]string
	g := NewGate(ModeWork, Rules{}, func(Request, string) (bool, bool) {
		return true, true
	}, func(rules []string) error {
		got = append(got, rules)
		return nil
	})
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "ls; go test ./..."}
	if !g.Prompt(req, "测试") {
		t.Fatalf("Prompt 应放行")
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0], []string{"ls", "go test ./..."}) {
		t.Fatalf("应逐段持久化 [ls, go test ./...], got %v", got)
	}
	// 重定向段不进规则(重定向命令永远问)
	g2 := NewGate(ModeWork, Rules{}, func(Request, string) (bool, bool) {
		return true, true
	}, func(rules []string) error {
		got = append(got, rules)
		return nil
	})
	if !g2.Prompt(Request{Tool: "run_command", Action: ActionExecute, Command: "echo x > f.txt"}, "") {
		t.Fatalf("Prompt 应放行")
	}
	if len(got) != 1 {
		t.Fatalf("重定向段不得持久化, got %v", got)
	}
	// 切分失败:不持久化(切不动的命令不写进配置),会话 grant 仍生效
	g3 := NewGate(ModeWork, Rules{}, func(Request, string) (bool, bool) {
		return true, true
	}, func(rules []string) error {
		got = append(got, rules)
		return nil
	})
	splitFail := Request{Tool: "run_command", Action: ActionExecute, Command: `echo "未闭合`}
	if !g3.Prompt(splitFail, "") {
		t.Fatalf("Prompt 应放行")
	}
	if len(got) != 1 {
		t.Fatalf("切分失败不得持久化, got %v", got)
	}
	if d, _ := g3.Check(splitFail); d != Allow {
		t.Fatalf("会话 grant 仍应放行相同调用, got %s", d)
	}
}

// 持久化失败不回滚人工放行:只告警,本会话照常生效。
func TestGatePersistErrorNonFatal(t *testing.T) {
	g := NewGate(ModeWork, Rules{}, func(Request, string) (bool, bool) {
		return true, true
	}, func([]string) error { return errors.New("disk on fire") })
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "go vet"}
	if !g.Prompt(req, "") {
		t.Fatalf("持久化失败不得推翻人工放行")
	}
	if d, _ := g.Check(req); d != Allow {
		t.Fatalf("本会话 grant 应生效, got %s", d)
	}
}

// grant 不覆盖 Deny;黑名单决定在 yolo 下也不被 grant 提升。
func TestGrantNeverOverridesDeny(t *testing.T) {
	g := NewGate(ModeWork, Rules{DenyCommands: []string{"git push"}}, nil, nil)
	req := Request{Tool: "run_command", Action: ActionExecute, Command: "git push origin"}
	g.grant(req)
	if d, _ := g.Check(req); d != Deny {
		t.Fatalf("deny 不得被 grant 覆盖, got %s", d)
	}
}

// nil Gate fail-safe:拒绝且不问——工具拿着没装配的门也不会 panic。
func TestNilGateFailsSafe(t *testing.T) {
	var g *Gate
	if d, reason := g.Check(Request{Tool: "run_command", Action: ActionExecute, Command: "ls"}); d != Deny || reason == "" {
		t.Fatalf("nil 门应拒绝并给原因, got %s(%s)", d, reason)
	}
	if g.Prompt(Request{}, "") {
		t.Fatalf("nil 门 Prompt 应拒绝")
	}
}

// yolo 档 Check 不问;plan 档文件写 deny 也不问。
func TestGateNeverAsksOnDenyOrYolo(t *testing.T) {
	asked := false
	g := NewGate(ModeYolo, Rules{}, func(Request, string) (bool, bool) {
		asked = true
		return true, false
	}, nil)
	if d, _ := g.Check(Request{Tool: "run_command", Action: ActionExecute, Command: "ls"}); d != Allow || asked {
		t.Fatalf("yolo 不应问, got %s asked=%v", d, asked)
	}
}
