package main

// childgatekeys65_test.go — 子代理问询的按键路径(#65 复核 R4,夹具见
// childgate65_test.go):模态开着时 Shift+Tab 只切主门,子代理的承诺不变;
// 非 TTY 的 y / a / n 与 stderr 提示按发起问询的门给,主门与非 TTY 常规
// 路径的既有输出不变。

import (
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/permission"
)

// 模态开着时 Shift+Tab 只切主门。子代理的问询重画后承诺不变,也不劝切档,
// 按 a 照旧不写配置;主门自己的问询才跟着新档位变(原有行为,留作对照)。
func TestChildAskIgnoresShiftTabWhileMainAskFollows(t *testing.T) {
	fx := newR4Fixture(t, permission.ModeDefault, permission.ModeDefault, r4Run(r4Command, true))
	done := fx.spawn()
	waitFor(t, "子代理的问询挂起", fx.src.permissionPending)
	if label := alwaysLabel(fx.modal()); label != r4LabelSession {
		t.Fatalf("切档前承诺 %q,应为 %q", label, r4LabelSession)
	}
	fx.shiftTab() // 主门 default → work;子门仍是 default
	screen := fx.modal()
	t.Logf("Shift+Tab 之后(主门 %s / 子门 default):\n%s", fx.main.Mode(), screen)
	if label := alwaysLabel(screen); label != r4LabelSession || strings.Contains(screen, "切档可写入配置") {
		t.Fatalf("主门切到 work 后子代理的承诺应仍是「仅本会话」且不劝切档, got %q:\n%s", label, screen)
	}
	fx.src.dispatch([]inputEvent{{Kind: evKey, Text: "a"}})
	fx.settle(done)
	if fx.count.asked != 1 || strings.Join(fx.notes(), "\n") != r4ChildNote {
		t.Fatalf("按 a 之后应只问 1 次并说明子代理按启动档位问询, asked=%d notes=%q", fx.count.asked, fx.notes())
	}
	if rules := fx.allowRules(); slices.Contains(rules, r4Command) {
		t.Fatalf("主门在 work 也不该替子代理写配置, allow_commands=%q", rules)
	}

	// 对照:主门自己的问询。同一次按键之后,承诺从「仅本会话」变成「写入配置」,
	// 按 a 真写配置;default 档那行「切档可写入配置」的指路在切档后消失。
	main := newR4Fixture(t, permission.ModeDefault, permission.ModeDefault, nil)
	asked := main.askFromMain("echo main-ran")
	waitFor(t, "主门的问询挂起", main.src.permissionPending)
	if screen := main.modal(); alwaysLabel(screen) != r4LabelSession || !strings.Contains(screen, "切档可写入配置") {
		t.Fatalf("主门 default 档应标「仅本会话」并指路切档:\n%s", screen)
	}
	main.shiftTab()
	screen = main.modal()
	t.Logf("主门的问询在 Shift+Tab 之后:\n%s", screen)
	if label := alwaysLabel(screen); label != r4LabelConfig || strings.Contains(screen, "切档可写入配置") {
		t.Fatalf("主门切到 work 后应标「写入配置」且不再劝切档, got %q:\n%s", label, screen)
	}
	main.src.dispatch([]inputEvent{{Kind: evKey, Text: "a"}})
	main.settle(asked)
	if !slices.Contains(main.allowRules(), "echo main-ran") || len(main.notes()) != 0 {
		t.Fatalf("主门在 work 档按 a 应写配置且不打说明, allow_commands=%q notes=%q", main.allowRules(), main.notes())
	}
}

// 非 TTY(管道 / 评测)没有模态:default 档按 a 的提示走 stderr,stdout 不动。
// 提示按发起问询的门给——子门在 default 照打(「--mode work」的指路对它同样
// 成立),子门在 work 不打;主门的 work+a 勘误照旧(以前 nil 门恒判 default)。
func TestChildAskNonTTYHintFollowsChildGate(t *testing.T) {
	const hint = "[提示] default 档「总是允许」只在本会话生效,不写入配置(要写入配置请 --mode work)。\n"
	cases := []struct {
		name    string
		forGate bool            // false = 主门的问询端(askDecision),true = 子门的(askDecisionFor)
		mode    permission.Mode // 发起问询的门的档位
		input   string
		want    string // stderr;空 = 一个字节都不写
	}{
		{"主门 default + a", false, permission.ModeDefault, "a", hint},
		{"主门 work + a", false, permission.ModeWork, "a", ""},
		{"子门 default + a", true, permission.ModeDefault, "a", hint},
		{"子门 work + a", true, permission.ModeWork, "a", ""},
		{"子门 default + y", true, permission.ModeDefault, "y", ""},
		{"子门 default + n", true, permission.ModeDefault, "n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inR, inW, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer inR.Close()
			defer inW.Close()
			var out strings.Builder
			src := newLineSource(inR, &out, true) // 非 TTY:restore 为 nil
			lines := make(chan string, 1)
			mode := func() permission.Mode { return tc.mode }
			ask := askDecision(src, lines, mode)
			if tc.forGate {
				ask = askDecisionFor(src, lines, mode)
			}
			lines <- tc.input
			var allow, always bool
			stderr := captureStderr(t, func() {
				allow, always = ask(permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: r4Command}, "r")
			})
			t.Logf("stdout=%q stderr=%q allow=%v always=%v", out.String(), stderr, allow, always)
			if stderr != tc.want || out.Len() != 0 {
				t.Fatalf("stdout=%q stderr=%q,应为 stdout 空、stderr %q", out.String(), stderr, tc.want)
			}
			switch tc.input {
			case "a":
				if !allow || !always {
					t.Fatalf("a 应为总是允许, got %v %v", allow, always)
				}
			case "y":
				if !allow || always {
					t.Fatalf("y 应为允许一次, got %v %v", allow, always)
				}
			default:
				if allow {
					t.Fatalf("n 应拒绝, got %v %v", allow, always)
				}
			}
		})
	}
}

// captureStderr 收集 fn 期间写到 os.Stderr 的字节。
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	got := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(r)
		got <- string(b)
	}()
	fn()
	w.Close()
	os.Stderr = old
	defer r.Close()
	return <-got
}
