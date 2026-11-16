package permission

import "testing"

// #14 语义表:default:文件自动/命令逐问;work:白名单命令自动;plan:只读,一切写直接拒;
// yolo:全自动仅黑名单拦。本文件钉死纯函数 Decide 的档位语义与规则优先级。

// 读默认全开:任何档位、任何规则下 read 都放行(#14:读默认全开)。
func TestDecideReadAlwaysAllowed(t *testing.T) {
	for _, mode := range []Mode{ModeDefault, ModeWork, ModePlan, ModeYolo} {
		d := Decide(mode, Rules{}, Request{Tool: "read_file", Action: ActionRead, RelPath: "a.txt", AbsPath: "/w/a.txt"})
		if d != Allow {
			t.Fatalf("mode=%s 读应放行, got %s", mode, d)
		}
	}
}

// default/work/yolo 档:工作目录内的文件写自动放行(#14:文件圈死自动)。
func TestDecideWriteAutoOutsidePlan(t *testing.T) {
	for _, mode := range []Mode{ModeDefault, ModeWork, ModeYolo} {
		d := Decide(mode, Rules{}, Request{Tool: "write_file", Action: ActionWrite, RelPath: "out.txt", AbsPath: "/w/out.txt"})
		if d != Allow {
			t.Fatalf("mode=%s 目录内写应自动放行, got %s", mode, d)
		}
	}
}

// plan 档只读:一切写直接拒(不是问——拒绝,让模型立刻知道该出计划别动手)。
func TestDecidePlanDeniesWrite(t *testing.T) {
	d := Decide(ModePlan, Rules{}, Request{Tool: "write_file", Action: ActionWrite, RelPath: "out.txt", AbsPath: "/w/out.txt"})
	if d != Deny {
		t.Fatalf("plan 档写应直接拒, got %s", d)
	}
}

// 未知动作 fail-safe → 问(宁问勿放)。
func TestDecideUnknownActionAsks(t *testing.T) {
	d := Decide(ModeYolo, Rules{}, Request{Tool: "mystery", Action: Action("teleport")})
	if d != Ask {
		t.Fatalf("未知动作应降级为问, got %s", d)
	}
}

// 未知档位 fail-safe → 问(宁问勿放)。
func TestDecideUnknownModeAsks(t *testing.T) {
	d := Decide(Mode("chaos"), Rules{}, Request{Tool: "write_file", Action: ActionWrite, RelPath: "x", AbsPath: "/w/x"})
	if d != Ask {
		t.Fatalf("未知档位应降级为问, got %s", d)
	}
}

// ParseMode 只认四档;非法值报错并列出合法值。
func TestParseMode(t *testing.T) {
	for _, s := range []string{"default", "work", "plan", "yolo"} {
		m, err := ParseMode(s)
		if err != nil || m != Mode(s) {
			t.Fatalf("ParseMode(%q) = %v, %v", s, m, err)
		}
	}
	if _, err := ParseMode("sudo"); err == nil {
		t.Fatalf("非法档位必须报错")
	}
}
