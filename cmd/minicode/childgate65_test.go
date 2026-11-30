package main

// childgate65_test.go — 子代理(task 子门)问询的授权范围标注(#65 复核 R4)。
//
// REPL 主门与 task 子门共用一个问询端,而 Shift+Tab 只切主门,子门停在启动
// 档位。以前标注读主门、落授权却走子门:启动 default 再切 work 后派子代理,
// 模态标「写入配置」却什么都不写;启动 work 再切回 default 后派子代理,标
// 「仅本会话」却把规则写进了配置。现在提示、选项与事后说明都读发起问询的
// 那扇门(task.Deps.AskForGate)。这里用真实的 task 工具与 run_command 走到
// 模态,对照三件事是否一致:屏上的承诺、实际落槌(配置文件 / 会话授权)、
// 按 a 之后的说明。按键路径(模态里的 Shift+Tab、非 TTY)见
// childgatekeys65_test.go;主门与非 TTY 常规路径的既有输出见
// linesource_v3_test.go。

import (
	"context"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/task"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui"
)

const (
	r4Command = "echo child-ran" // 普通命令:default 逐问;work 档不在 allow_commands 才问
	r4Danger  = "dd --version"   // 危险黑名单(dd):任何档位恒问;批准后也只是打印版本号

	// 模态上「总是允许 · …」的三种承诺。
	r4LabelSession = "总是允许 · 仅本会话"
	r4LabelConfig  = "总是允许 · 写入配置"
	r4LabelOnce    = "总是允许 · 仅此一次"

	// 子代理在 default 档按 a 之后的事后说明。
	r4ChildNote = "[提示] 子代理(启动档位 default):「总是允许」只对本次子代理生效,不写入配置"
)

// r4Model 脚本化子模型:每次 Generate 回放一条结果,剧本用完回最终文字。
type r4Model struct{ steps []llm.Result }

func (m *r4Model) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	if len(m.steps) == 0 {
		return llm.Result{Text: "子代理完成"}, nil
	}
	r := m.steps[0]
	m.steps = m.steps[1:]
	return r, nil
}

func (m *r4Model) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("r4Model 不支持流式")
}

// r4Run 让子代理调一次 run_command;again = 同一条命令再调一次(看会话授权)。
func r4Run(command string, again bool) *r4Model {
	m := &r4Model{steps: []llm.Result{r4Call("c1", command)}}
	if again {
		m.steps = append(m.steps, r4Call("c2", command))
	}
	return m
}

func r4Call(id, command string) llm.Result {
	return llm.Result{ToolCalls: []llm.ToolCall{{ID: id, Name: "run_command", Input: map[string]any{"command": command}}}}
}

// r4TwoRuns 同一个 task 工具先后派两个子代理:第一个把同一条命令调两次,第二个再调一次。
func r4TwoRuns(command string) *r4Model {
	return &r4Model{steps: []llm.Result{
		r4Call("c1", command), r4Call("c2", command), {Text: "done"},
		r4Call("c3", command), {Text: "done"},
	}}
}

// r4Count 记录问到人几次、放行几次(挂在 src.permObs 上)。
type r4Count struct{ asked, allowed int }

func (c *r4Count) PermissionAsked(permission.Request) { c.asked++ }
func (c *r4Count) PermissionResolved(allow bool) {
	if allow {
		c.allowed++
	}
}

type r4Fixture struct {
	t     *testing.T
	dir   string // 独立的临时项目目录:.minicode.toml 的读写只发生在这里
	f     *altFixture
	src   *lineSource
	main  *permission.Gate
	lines chan string
	count *r4Count
	tool  tools.Tool
}

// newR4Fixture 按 repl.go 的接线搭出主门与 task 工具:startup 是 minicode 的
// 启动档位(子门停在它上面),main 是 Shift+Tab 之后主门的当前档位。
func newR4Fixture(t *testing.T, startup, main permission.Mode, model *r4Model) *r4Fixture {
	t.Helper()
	withTheme(t, theme.Spectrum())
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir) // 授权持久化走真实的 AppendAllowCommands,只落在这个临时目录
	if err := os.WriteFile(filepath.Join(dir, ".minicode.toml"), []byte("[permissions]\nallow_commands = [\"go test\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rules, err := config.LoadPermissions()
	if err != nil {
		t.Fatal(err)
	}
	f := newAltFixture(t)
	f.box.th = theme.Spectrum()
	f.box.DrawPrompt(theme.Spectrum(), "")
	f.screen()
	lines := make(chan string)
	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser(), modeKeys: make(chan struct{}, 1)}
	src.restore = func() {} // 伪装 TTY:问询走模态
	src.history = newPromptHistory()
	count := &r4Count{}
	src.permObs = count

	// repl.go:主门的问询端读主门(Shift+Tab 切得到它)。
	var mainGate *permission.Gate
	ask := askDecision(src, lines, lateGateMode(&mainGate))
	mainGate = permission.NewGate(main, rules, ask, config.AppendAllowCommands)

	// repl.go + internal/task:子门的问询端经 AskForGate 绑到子门自己。
	tool := task.NewTool(task.Deps{
		Base: dir, Mode: startup, Rules: rules,
		AskForGate: func(mode func() permission.Mode) permission.AskFunc { return askDecisionFor(src, lines, mode) },
		Persist:    config.AppendAllowCommands,
		Toolset: func(gate *permission.Gate) []tools.Tool { // 真实的 run_command:判定、问询、执行
			return []tools.Tool{tools.NewCommandRunner().NewTool(dir, gate)}
		},
		MainModel:     model,
		MainModelName: "r4-model",
	})
	return &r4Fixture{t: t, dir: dir, f: f, src: src, main: mainGate, lines: lines, count: count, tool: tool}
}

// spawn 派一个子代理(子门的档位 = 启动档位),它的 Ask 冒泡到同一个问询端。
func (fx *r4Fixture) spawn() <-chan string {
	done := make(chan string, 1)
	go func() {
		out, _ := fx.tool.Run(context.Background(), map[string]any{"prompt": "跑一条命令"})
		done <- out
	}()
	return done
}

// askFromMain 让主门的工具问一次(对照:主门的模态跟着 Shift+Tab 变)。
func (fx *r4Fixture) askFromMain(command string) <-chan string {
	done := make(chan string, 1)
	run := tools.NewCommandRunner().NewTool(fx.dir, fx.main)
	go func() {
		out, _ := run.Run(context.Background(), map[string]any{"command": command})
		done <- out
	}()
	return done
}

// modal 把积攒的字节渲染成屏,返回底部保留区(模态所在)的可见文字。
func (fx *r4Fixture) modal() string {
	fx.t.Helper()
	return tui.Strip(joinRows(fx.f.screen()[15:]))
}

// configFile 项目配置的原文;没有文件时如实说明。
func (fx *r4Fixture) configFile() string {
	fx.t.Helper()
	b, err := os.ReadFile(filepath.Join(fx.dir, ".minicode.toml"))
	if errors.Is(err, os.ErrNotExist) {
		return "(无配置文件)"
	}
	if err != nil {
		fx.t.Fatal(err)
	}
	return string(b)
}

// allowRules 配置里现在的 allow_commands。
func (fx *r4Fixture) allowRules() []string {
	fx.t.Helper()
	rules, err := config.LoadPermissions()
	if err != nil {
		fx.t.Fatal(err)
	}
	return rules.AllowCommands
}

// notes 正文流里的 [提示] 行(按 a 之后的事后说明落在这里)。
func (fx *r4Fixture) notes() []string {
	fx.t.Helper()
	fx.f.tr.mu.Lock()
	defer fx.f.tr.mu.Unlock()
	var out []string
	for _, l := range fx.f.tr.lines {
		if s := strings.TrimSpace(tui.Strip(l)); strings.Contains(s, "[提示]") {
			out = append(out, s)
		}
	}
	return out
}

// settle 等工具跑完;期间再冒出来的问询(恒问的命令的下一次调用)一律拒绝
// ——只数它问没问,那一次的结果不在断言范围内。
func (fx *r4Fixture) settle(done <-chan string) string {
	fx.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case out := <-done:
			return out
		default:
		}
		if time.Now().After(deadline) {
			fx.t.Fatalf("工具未结束(仍在问询=%v)", fx.src.permissionPending())
		}
		if fx.src.permissionPending() {
			fx.src.dispatch([]inputEvent{{Kind: evKey, Text: "n"}})
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// alwaysLabel 屏上「总是允许 · …」选项的完整文字;三种承诺都不在则返回空串。
func alwaysLabel(screen string) string {
	for _, label := range []string{r4LabelSession, r4LabelConfig, r4LabelOnce} {
		if strings.Contains(screen, label) {
			return label
		}
	}
	return ""
}

// shiftTab 模态里按 Shift+Tab,并把主循环的那一步演完:切主门、按新档位重画。
func (fx *r4Fixture) shiftTab() {
	fx.t.Helper()
	fx.src.dispatch([]inputEvent{{Kind: evShiftTab}})
	select {
	case <-fx.src.modeKeys:
	case <-time.After(2 * time.Second):
		fx.t.Fatal("模态里的 Shift+Tab 应放行到 modeKeys")
	}
	fx.main.SetMode(permission.NextMode(fx.main.Mode()))
	fx.src.RefreshPermission()
}

// 两个方向、default / work、只允许本次 / 拒绝 / 危险恒问:屏上的承诺必须与
// 实际落槌一致——说「写入配置」就真写,说「仅本会话」就不写且本会话不再问,
// 说「仅此一次」就不落任何授权。子门的档位是启动档位,不跟随主门。
func TestChildAskScopeMatchesActualGrant(t *testing.T) {
	const (
		reasonDefault = "命令默认逐条确认(default 档)"
		reasonWork    = `段 "echo child-ran" 不在 allow_commands,降级为人工确认`
		reasonDanger  = "危险命令黑名单: dd 裸写设备/磁盘,必须人工确认(任何档位与规则都豁免不了)"
	)
	cases := []struct {
		name    string
		startup permission.Mode // 启动档位 = 子门档位
		main    permission.Mode // Shift+Tab 之后主门的当前档位
		command string
		key     string // 用户按键
		reason  string // 模态上的原因行:按子门档位给的,与承诺同源
		label   string // 屏上「总是允许 · …」的承诺
		asked   int    // 按 a 时同一条命令调两次:问到人几次;其余按键只调一次
		allowed int    // 其中本用例放行几次
		note    string // 按 a 之后的说明;空 = 不打
	}{
		{
			name: "启动 default → 切 work,按 a", startup: permission.ModeDefault, main: permission.ModeWork,
			command: r4Command, key: "a", reason: reasonDefault, label: r4LabelSession,
			asked: 1, allowed: 1, note: r4ChildNote,
		},
		{
			name: "启动 work → 切 default,按 a", startup: permission.ModeWork, main: permission.ModeDefault,
			command: r4Command, key: "a", reason: reasonWork, label: r4LabelConfig,
			asked: 1, allowed: 1,
		},
		{
			name: "启动 default → 切 work,只允许本次", startup: permission.ModeDefault, main: permission.ModeWork,
			command: r4Command, key: "y", reason: reasonDefault, label: r4LabelSession,
			asked: 1, allowed: 1,
		},
		{
			name: "启动 default → 切 work,拒绝", startup: permission.ModeDefault, main: permission.ModeWork,
			command: r4Command, key: "n", reason: reasonDefault, label: r4LabelSession,
			asked: 1,
		},
		{
			name: "启动 work → 切 default,只允许本次", startup: permission.ModeWork, main: permission.ModeDefault,
			command: r4Command, key: "y", reason: reasonWork, label: r4LabelConfig,
			asked: 1, allowed: 1,
		},
		{
			name: "启动 work → 切 default,拒绝", startup: permission.ModeWork, main: permission.ModeDefault,
			command: r4Command, key: "n", reason: reasonWork, label: r4LabelConfig,
			asked: 1,
		},
		{
			name: "启动 default → 切 work,危险命令按 a", startup: permission.ModeDefault, main: permission.ModeWork,
			command: r4Danger, key: "a", reason: reasonDanger, label: r4LabelOnce,
			asked: 2, allowed: 1,
		},
		{
			name: "启动 work → 切 default,危险命令按 a", startup: permission.ModeWork, main: permission.ModeDefault,
			command: r4Danger, key: "a", reason: reasonDanger, label: r4LabelOnce,
			asked: 2, allowed: 1,
		},
		{
			name: "启动 default 没切档,按 a", startup: permission.ModeDefault, main: permission.ModeDefault,
			command: r4Command, key: "a", reason: reasonDefault, label: r4LabelSession,
			asked: 1, allowed: 1, note: r4ChildNote,
		},
		{
			name: "启动 work 没切档,按 a", startup: permission.ModeWork, main: permission.ModeWork,
			command: r4Command, key: "a", reason: reasonWork, label: r4LabelConfig,
			asked: 1, allowed: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newR4Fixture(t, tc.startup, tc.main, r4Run(tc.command, tc.key == "a"))
			before := fx.configFile()
			done := fx.spawn()
			waitFor(t, "子代理的问询挂起", fx.src.permissionPending)
			screen := fx.modal()
			t.Logf("模态(主门 %s / 子门 %s):\n%s", tc.main, tc.startup, screen)
			if label := alwaysLabel(screen); label != tc.label {
				t.Fatalf("屏上承诺 %q,应为 %q:\n%s", label, tc.label, screen)
			}
			if !strings.Contains(screen, tc.reason) {
				t.Fatalf("原因行应按子门档位给 %q:\n%s", tc.reason, screen)
			}
			// 子门的档位切不到:模态不劝「切档可写入配置」(主门已在 work 时更不该劝)
			if strings.Contains(screen, "切档可写入配置") {
				t.Fatalf("子代理的问询不该劝切档:\n%s", screen)
			}

			fx.src.dispatch([]inputEvent{{Kind: evKey, Text: tc.key}})
			fx.settle(done)
			after := fx.configFile()
			notes := fx.notes()
			t.Logf("按 %s 之后:问到 %d 次、放行 %d 次;配置 %q → %q;说明 %q",
				tc.key, fx.count.asked, fx.count.allowed, before, after, notes)
			// 承诺 ↔ 实际落槌
			switch {
			case tc.key != "a": // 只允许本次 / 拒绝:不落任何授权
				if after != before {
					t.Fatalf("%s 不得写配置: %q → %q", tc.key, before, after)
				}
			case tc.label == r4LabelConfig: // 说了写就真写:下次以 work 档启动即自动放行
				if after == before || !slices.Contains(fx.allowRules(), tc.command) {
					t.Fatalf("承诺「写入配置」却没写:配置 %q,allow_commands=%q", after, fx.allowRules())
				}
			case tc.label == r4LabelSession: // 说了只在本会话:不碰配置,同一条命令不再问
				if after != before || fx.count.asked != 1 {
					t.Fatalf("承诺「仅本会话」与实际不符:配置 %q → %q,问到 %d 次", before, after, fx.count.asked)
				}
			default: // 仅此一次:不落任何授权,下一次照样问
				if after != before || fx.count.asked != 2 {
					t.Fatalf("承诺「仅此一次」与实际不符:配置 %q → %q,问到 %d 次", before, after, fx.count.asked)
				}
			}
			if fx.count.asked != tc.asked || fx.count.allowed != tc.allowed {
				t.Fatalf("问到 %d 次、放行 %d 次,应为 %d / %d", fx.count.asked, fx.count.allowed, tc.asked, tc.allowed)
			}
			// 事后说明 ↔ 承诺:只有「default 档 + 本会话」需要说明;切档对子代理无效,所以不说「切 work」
			want := []string{}
			if tc.note != "" {
				want = append(want, tc.note)
			}
			if strings.Join(notes, "\n") != strings.Join(want, "\n") {
				t.Fatalf("事后说明 %q,应为 %q", notes, want)
			}
		})
	}
}

// 「仅本会话」对子代理的含义:授权落在这一次子代理的门里,同一次运行内不再
// 问;下一个子代理换一扇新门,照样问——事后说明里「只对本次子代理生效」说
// 的就是它,配置始终不动。
func TestChildSessionGrantStaysWithThatSubAgent(t *testing.T) {
	fx := newR4Fixture(t, permission.ModeDefault, permission.ModeDefault, r4TwoRuns(r4Command))
	first := fx.spawn()
	waitFor(t, "第一个子代理的问询挂起", fx.src.permissionPending)
	fx.src.dispatch([]inputEvent{{Kind: evKey, Text: "a"}})
	fx.settle(first)
	if fx.count.asked != 1 {
		t.Fatalf("第一个子代理内同一条命令应只问 1 次, got %d", fx.count.asked)
	}
	second := fx.spawn()
	waitFor(t, "下一个子代理照样问", fx.src.permissionPending)
	if label := alwaysLabel(fx.modal()); label != r4LabelSession {
		t.Fatalf("第二个子代理的承诺 %q,应为 %q", label, r4LabelSession)
	}
	fx.src.dispatch([]inputEvent{{Kind: evKey, Text: "a"}})
	fx.settle(second)
	if notes := fx.notes(); fx.count.asked != 2 || len(notes) != 2 || notes[0] != r4ChildNote || notes[1] != r4ChildNote {
		t.Fatalf("两个子代理各问一次、各说明一次, asked=%d notes=%q", fx.count.asked, notes)
	}
	if rules := fx.allowRules(); slices.Contains(rules, r4Command) {
		t.Fatalf("子代理的会话授权不得写进配置, allow_commands=%q", rules)
	}
}

// 子代理的事后说明也要在一行内(80 列):固定布局下它进正文流,折行会多占一行。
func TestChildAlwaysNoteFitsOneLineAt80(t *testing.T) {
	line := tui.Strip(theme.Spectrum().RenderWhisper("  " + r4ChildNote))
	if w := displayWidth(line); w > 79 {
		t.Fatalf("提示宽 %d 超出 80 列正文宽度: %q", w, line)
	}
}
