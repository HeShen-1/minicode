package main

// lifecycle65_test.go — 执行生命周期与权限(#65):工具行的
// 「等你确认 → 获批后执行 → 完成 / 失败 / 未执行」、权限问询驱动工具行、
// 「总是允许」的范围提示落进正文流,以及 line-mode / plain 历史路径的同口径。
//
// 忙时输入与转轮见 busyinput65_test.go;授权期间布局消失/回来见 permlayout65_test.go。

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// displayWidth 去 SGR 后的显示宽度。
func displayWidth(s string) int { return uniseg.StringWidth(tui.Strip(s)) }

// eclipse 主题的语义色(RenderToolLine/RenderToolDenied 的 SGR 里出现)。
const (
	eclipseWarn = "38;2;245;166;49"
	eclipseErr  = "38;2;242;107;122"
	eclipseOk   = "38;2;124;224;195"
)

// 同一条命令:问询挂起时写「等待确认」,批准后才是「运行中」,耗时不含等人。
func TestToolLineAwaitApproveThenRun(t *testing.T) {
	withTheme(t, theme.Eclipse())
	f := newAltFixture(t)
	tv := newToolView(f.tr, func() int { return 80 }, t.TempDir())
	in := map[string]any{"command": "sleep 2"}
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "sleep 2"}

	if !tv.Start("run_command", in) {
		t.Fatal("固定布局 + 非 plain 应启用实时工具行")
	}
	if line := lastLine(f.tr); !strings.Contains(line, "运行中…") {
		t.Fatalf("工具开始先落运行行, got %q", line)
	}

	tv.PermissionAsked(req) // 权限模态弹出:命令还没有执行
	if line := lastLine(f.tr); !strings.Contains(line, "等待确认") || strings.Contains(line, "运行中") {
		t.Fatalf("等授权时工具行不得写运行中, got %q", line)
	}
	tv.PermissionAsked(req)     // 重复通知不叠加计时
	tv.PermissionResolved(true) // 落槌:批准
	if line := lastLine(f.tr); !strings.Contains(line, "运行中…") {
		t.Fatalf("批准后应回到运行中, got %q", line)
	}

	tv.mu.Lock()
	tv.cur.waited = 8 * time.Second // 用户想了 8 秒才按 y
	tv.mu.Unlock()
	if !tv.Finish("run_command", in, "[exit 0]\nok", false, 9*time.Second) {
		t.Fatal("应命中原行")
	}
	raw := f.tr.lines[len(f.tr.lines)-1]
	line := tui.Strip(raw)
	if line = strings.TrimSpace(line); !strings.HasPrefix(line, "✔") || !strings.Contains(line, "exit 0") || !strings.Contains(line, "1.0s") {
		t.Fatalf("耗时只算真正执行的 1s, got %q", line)
	}
	if !strings.Contains(raw, eclipseOk) {
		t.Fatalf("完成行应用 Ok 色, got %q", raw)
	}
}

// 拒绝与规则拒绝 = 未执行:失败字形、Warn 色、不显示耗时;非零退出码 =
// 执行失败:失败字形、Err 色、带耗时。绝不把失败画成成功。
func TestToolLineDeniedAndFailedStates(t *testing.T) {
	withTheme(t, theme.Eclipse())
	f := newAltFixture(t)
	tv := newToolView(f.tr, func() int { return 80 }, t.TempDir())
	in := map[string]any{"command": "make check"}
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "make check"}
	lastRaw := func() string { return f.tr.lines[len(f.tr.lines)-1] }

	// 人工拒绝(Esc / n):等了 90 秒才拒绝
	tv.Start("run_command", in)
	tv.PermissionAsked(req)
	tv.PermissionResolved(false)
	tv.Finish("run_command", in, "用户拒绝执行该命令。", false, 90*time.Second)
	raw, line := lastRaw(), lastLine(f.tr)
	if line = strings.TrimSpace(line); !strings.HasPrefix(line, "✖") || !strings.Contains(line, "用户拒绝执行该命令。") {
		t.Fatalf("拒绝应显示未执行与原因, got %q", line)
	}
	if !strings.Contains(raw, eclipseWarn) || strings.Contains(raw, eclipseErr) || strings.Contains(raw, eclipseOk) {
		t.Fatalf("未执行用 Warn 色(区别于执行失败的 Err 色), got %q", raw)
	}
	if strings.Contains(line, "90") || strings.Contains(line, "ms") {
		t.Fatalf("未执行不显示耗时(那是在等人), got %q", line)
	}
	if strings.Contains(line, "▸") {
		t.Fatalf("拒绝没有可展开的明细, got %q", line)
	}

	// 权限规则直接拒绝(plan 档只读):同样未执行
	tv.Start("run_command", in)
	tv.Finish("run_command", in, "错误: 权限拒绝: plan 档只读:段 \"make check\" 不在只读白名单", true, time.Millisecond)
	raw, line = lastRaw(), lastLine(f.tr)
	if line = strings.TrimSpace(line); !strings.HasPrefix(line, "✖") || !strings.Contains(line, "权限拒绝") || !strings.Contains(raw, eclipseWarn) || strings.Contains(line, "ms") {
		t.Fatalf("规则拒绝应按未执行显示, got %q", raw)
	}

	// 执行了但失败(exit 3):工具层不算错误,工具行必须画成失败
	tv.Start("run_command", in)
	tv.Finish("run_command", in, "[exit 3]\nmake: *** [check] Error 1", false, 2*time.Millisecond)
	raw, line = lastRaw(), lastLine(f.tr)
	if line = strings.TrimSpace(line); !strings.HasPrefix(line, "✖") || !strings.Contains(line, "exit 3") || !strings.Contains(line, "2ms") {
		t.Fatalf("非零退出码应显示失败态与耗时, got %q", line)
	}
	if !strings.Contains(raw, eclipseErr) || strings.Contains(raw, eclipseOk) {
		t.Fatalf("执行失败用 Err 色, got %q", raw)
	}
}

func TestCommandFailedAndDenialDetection(t *testing.T) {
	for _, tc := range []struct {
		name, preview string
		want          bool
	}{
		{"run_command", "[exit 0]\nok", false},
		{"run_command", "[exit 1]\n", true},
		{"run_command", "[exit 127]\nsh: not found", true},
		{"run_command", "错误: 命令无法启动", false}, // 已是工具层错误
		{"read_file", "[exit 3]\n", false},   // 只有命令看退出码
		{"task_output", "[exit 2]\n", false},
	} {
		if got := commandFailed(tc.name, tc.preview); got != tc.want {
			t.Errorf("commandFailed(%q,%q)=%v want %v", tc.name, tc.preview, got, tc.want)
		}
	}
	for _, s := range []string{"用户拒绝执行该命令。", "用户拒绝写入该文件。", "用户拒绝了计划,未执行。",
		"错误: 权限拒绝: plan 档只读", "错误: MCP 工具未获批准: x", "错误: MCP 工具被权限拒绝: x"} {
		if !isDenial(s) {
			t.Errorf("isDenial(%q) 应为真", s)
		}
	}
	for _, s := range []string{"[exit 1]\n", "错误: 命令无法启动", "用户要求再检查一遍", ""} {
		if isDenial(s) {
			t.Errorf("isDenial(%q) 应为假", s)
		}
	}
}

// 未执行行的主题渲染:失败字形 + Warn 色、没有耗时与悬空分隔符。
func TestThemeRendersWaitingAndDeniedToolLines(t *testing.T) {
	for name, th := range map[string]theme.Theme{"eclipse": theme.Eclipse(), "custom": theme.Eclipse().Overlay(theme.Theme{ToolGlyphErr: "!"})} {
		in := map[string]any{"command": "rm x"}
		waiting := th.RenderToolWaiting("run_command", in)
		if plain := tui.Strip(waiting); !strings.Contains(plain, "等待确认") || strings.Contains(plain, "运行中") {
			t.Errorf("%s: 等待行 %q", name, plain)
		}
		denied := th.RenderToolDenied("run_command", in, "用户拒绝执行该命令。")
		plain := tui.Strip(denied)
		if !strings.Contains(plain, th.ToolGlyphErr) || !strings.Contains(plain, "用户拒绝执行该命令。") {
			t.Errorf("%s: 未执行行 %q", name, plain)
		}
		if strings.HasSuffix(strings.TrimSpace(plain), "·") || strings.Contains(plain, "{") {
			t.Errorf("%s: 未执行行不该有悬空分隔符或未替换占位符 %q", name, plain)
		}
	}
	// plain 没有状态字形:两个渲染都不产 SGR(字节契约的同一纪律)
	if got := theme.Plain().RenderToolDenied("run_command", nil, "x"); strings.Contains(got, "\x1b") {
		t.Fatalf("plain 不着色, got %q", got)
	}
}

// permObsTap 记录问询通知,同时转给真实的观察者(replChrome → 工具行)。
type permObsTap struct {
	next     permissionObserver
	asked    []permission.Request
	resolved []bool
}

func (l *permObsTap) PermissionAsked(req permission.Request) {
	l.asked = append(l.asked, req)
	l.next.PermissionAsked(req)
}

func (l *permObsTap) PermissionResolved(allow bool) {
	l.resolved = append(l.resolved, allow)
	l.next.PermissionResolved(allow)
}

// 权限问询端在挂起/落槌时通知观察者;子代理冒泡的问询不改主工具(task)行。
func TestAskDecisionNotifiesPermissionObserver(t *testing.T) {
	withTheme(t, theme.Eclipse())
	f := newAltFixture(t)
	f.box.th = theme.Eclipse()
	f.box.active = true
	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser()}
	src.restore = func() {} // 伪装 TTY
	src.history = newPromptHistory()
	tv := newToolView(f.tr, func() int { return 80 }, t.TempDir())
	log := &permObsTap{next: &replChrome{w: f.buf, tool: tv}}
	src.permObs = log
	tv.Start("run_command", map[string]any{"command": "ls"})

	ask := askDecision(src, nil, func() permission.Mode { return permission.ModeDefault })
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "ls"}
	got := make(chan permDecision, 1)
	go func() {
		a, al := ask(req, "命令默认逐条确认(default 档)")
		got <- permDecision{allow: a, always: al}
	}()
	waitFor(t, "模态打开", func() bool { return f.box.PermissionActive() })
	waitFor(t, "问询通知", func() bool { return len(log.asked) == 1 })
	if line := lastLine(f.tr); !strings.Contains(line, "等待确认") {
		t.Fatalf("模态弹出时工具行应切到等待确认, got %q", line)
	}
	// 屏上:工具行在正文区写「等待确认」,底栏是模态,两边说法一致
	screen := f.screen()
	if row := f.vt.find("等待确认"); row < 1 || row > 14 {
		t.Fatalf("等待确认应在滚动区, got row %d:\n%s", row, strings.Join(screen, "\n"))
	}
	if screen[18] == "" || screen[23] == "" {
		t.Fatalf("模态应占底部保留区, got %q", screen[15:])
	}
	if strings.Contains(joinRows(screen[15:]), "运行中") {
		t.Fatalf("模态开着时不能有运行中的说法, got %q", screen[15:])
	}

	src.dispatch([]inputEvent{{Kind: evKey, Text: "y"}})
	select {
	case d := <-got:
		if !d.allow || d.always {
			t.Fatalf("y 应允许一次, got %+v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("模态未落槌")
	}
	if len(log.resolved) != 1 || !log.resolved[0] {
		t.Fatalf("落槌应通知观察者(allow=true), got %v", log.resolved)
	}
	if line := lastLine(f.tr); !strings.Contains(line, "运行中…") {
		t.Fatalf("批准后工具行回到运行中, got %q", line)
	}

	// 子代理里冒泡上来的问询:task 那一行同样写「等待确认」;子代理的命令被拒
	// 不等于 task 被拒——它继续跑,那一行不留未执行态。
	tv.Finish("run_command", map[string]any{"command": "ls"}, "a.txt", false, time.Millisecond)
	tv.Start("task", map[string]any{"prompt": "sub"})
	tv.PermissionAsked(permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "ls"})
	if line := lastLine(f.tr); !strings.Contains(line, "等待确认") {
		t.Fatalf("子代理等授权时 task 行也应写等待确认, got %q", line)
	}
	tv.PermissionResolved(false)
	if line := lastLine(f.tr); !strings.Contains(line, "运行中…") || strings.Contains(line, "✖") {
		t.Fatalf("子代理的命令被拒后 task 应回到运行中, got %q", line)
	}
	tv.Finish("task", map[string]any{"prompt": "sub"}, "子代理完成", false, time.Second)
	if line := strings.TrimSpace(lastLine(f.tr)); !strings.HasPrefix(line, "✔") {
		t.Fatalf("task 行应收口为完成, got %q", line)
	}
}

// default 档按 a 之后的范围提示进正文流(回看里也在),不再顺着光标写进输入行。
func TestAlwaysScopeHintLandsInTranscript(t *testing.T) {
	withTheme(t, theme.Eclipse())
	f := newAltFixture(t)
	f.box.DrawPrompt(theme.Eclipse(), "")
	before := f.screen()

	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser()}
	src.say("[提示] default 档「总是允许」只在本会话生效,不写入配置;要写入请切 work 档")

	if len(f.tr.lines) != 1 || !strings.Contains(tui.Strip(f.tr.lines[0]), "[提示] default 档") {
		t.Fatalf("提示应记进 transcript 账本, got %q", f.tr.lines)
	}
	after := f.screen()
	if joinRows(after[15:]) != joinRows(before[15:]) {
		t.Fatalf("提示不得写进底部输入区:\n before %q\n after  %q", before[15:], after[15:])
	}
	if after[1] == "" || !strings.Contains(after[1], "[提示]") {
		t.Fatalf("提示应落在滚动区首行, got %q", after[1])
	}

	// line-mode:照旧直写屏幕,字节不变
	var lb bytes.Buffer
	ls := &lineSource{out: &lb}
	ls.say("提示")
	if lb.String() != "  提示\n" {
		t.Fatalf("line-mode 提示字节不变, got %q", lb.String())
	}
}

// 提示在一行内(80 列):固定布局下它进正文流,折行会多占一行。
func TestAlwaysScopeHintFitsOneLineAt80(t *testing.T) {
	line := tui.Strip(theme.Eclipse().RenderWhisper("  [提示] default 档「总是允许」只在本会话生效,不写入配置;要写入请切 work 档"))
	if w := displayWidth(line); w > 79 {
		t.Fatalf("提示宽 %d 超出 80 列正文宽度: %q", w, line)
	}
}

// 问询端的档位读取器必须「调用时才读门」。以前传的是 gate.Mode 方法值:门
// 在那之后才构造,方法值把 nil 接收者存了下来,问询端永远读到 default 档。
func TestGateModeReaderSeesGateAssignedLater(t *testing.T) {
	var gate *permission.Gate
	mode := lateGateMode(&gate)
	if got := mode(); got != permission.ModeDefault {
		t.Fatalf("门未构造时应 fail-safe 读成 default, got %q", got)
	}
	gate = permission.NewGate(permission.ModeYolo, permission.Rules{}, nil, nil)
	if got := mode(); got != permission.ModeYolo {
		t.Fatalf("门构造后应读到真实档位, got %q", got)
	}
	gate.SetMode(permission.ModeWork)
	if got := mode(); got != permission.ModeWork {
		t.Fatalf("Shift+Tab 换档后应跟随, got %q", got)
	}
}

// 非固定布局:工具行不启用实时重画,权限通知是 no-op(不 panic、不写字节)。
func TestPermissionObserverNoopWithoutLiveToolLine(t *testing.T) {
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	tv := newToolView(nil, func() int { return 80 }, t.TempDir())
	tv.PermissionAsked(permission.Request{Tool: "run_command"})
	tv.PermissionResolved(true)
	if buf.Len() != 0 {
		t.Fatalf("不应有输出, got %q", buf.String())
	}
	var none *toolView
	none.PermissionAsked(permission.Request{})
	none.PermissionResolved(false)
}

// line-mode / plain 的历史路径(完成后才打一行)与固定布局同一口径:拒绝是
// 未执行(不带「执行了多久」的耗时),耗时不含等人授权;非零退出码是失败。
func TestLegacyToolLineDenialAndWaitingTime(t *testing.T) {
	oldTTY := statusTTY
	statusTTY = true // 历史路径的新口径只在交互 TTY 上生效
	t.Cleanup(func() { statusTTY = oldTTY })
	for name, th := range map[string]theme.Theme{"eclipse": theme.Eclipse(), "custom": theme.Eclipse().Overlay(theme.Theme{ToolGlyphErr: "!"})} {
		withTheme(t, th)
		var buf bytes.Buffer
		c := replChrome{w: &buf, clock: &permClock{}}
		in := map[string]any{"command": "make check"}
		req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "make check"}

		c.PermissionAsked(req)
		c.PermissionResolved(false)
		c.ToolCalled("run_command", in, "用户拒绝执行该命令。", false, 90*time.Second)
		line := strings.TrimSpace(tui.Strip(buf.String()))
		if !strings.Contains(line, th.ToolGlyphErr) || !strings.Contains(line, "用户拒绝执行该命令。") {
			t.Errorf("%s: 拒绝行 %q", name, line)
		}
		if strings.Contains(line, "90") {
			t.Errorf("%s: 拒绝行不该带耗时 %q", name, line)
		}

		buf.Reset()
		c.PermissionAsked(req)
		c.clock.since.Store(time.Now().Add(-8 * time.Second).UnixNano()) // 用户想了 8 秒才按 y
		c.PermissionResolved(true)
		c.ToolCalled("run_command", in, "[exit 0]\nok", false, 9*time.Second)
		// 9s − 8s ≈ 1s:取整边界随耗时落在 999ms / 1.0s 之间。
		if line := strings.TrimSpace(tui.Strip(buf.String())); !strings.Contains(line, "exit 0") ||
			!(strings.Contains(line, "1.0s") || strings.Contains(line, "999ms")) {
			t.Errorf("%s: 耗时应扣掉等待 %q", name, line)
		}

		buf.Reset()
		c.ToolCalled("run_command", in, "[exit 2]\n", false, 3*time.Millisecond)
		if line := strings.TrimSpace(tui.Strip(buf.String())); !strings.Contains(line, th.ToolGlyphErr) || !strings.Contains(line, "exit 2") {
			t.Errorf("%s: 非零退出码应显示失败字形 %q", name, line)
		}
	}
	// plain 的历史格式没有状态字形与耗时占位:同一模板原样输出(字节契约)。
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	c := replChrome{w: &buf, clock: &permClock{}}
	c.PermissionAsked(permission.Request{Tool: "run_command"})
	c.PermissionResolved(false)
	c.ToolCalled("run_command", map[string]any{"command": "ls"}, "用户拒绝执行该命令。", false, time.Second)
	if buf.String() != "  [tool] run_command(map[command:ls]) → \"用户拒绝执行该命令。\"\n" {
		t.Fatalf("plain 工具行字节不变, got %q", buf.String())
	}

	// 非 TTY(管道/评测)即便显式选了个性主题,也保持历史渲染:失败字形照旧由
	// 工具层的 isErr 决定,耗时原样,拒绝行不换样式。
	withTheme(t, theme.Eclipse())
	statusTTY = false
	buf.Reset()
	c = replChrome{w: &buf, clock: &permClock{}}
	c.PermissionAsked(permission.Request{Tool: "run_command"})
	c.clock.since.Store(time.Now().Add(-8 * time.Second).UnixNano())
	c.PermissionResolved(false)
	c.ToolCalled("run_command", map[string]any{"command": "ls"}, "用户拒绝执行该命令。", false, 9*time.Second)
	if got := tui.Strip(buf.String()); !strings.Contains(got, "· 9.0s") {
		t.Fatalf("非 TTY 的历史路径不扣等待时间, got %q", got)
	}
	buf.Reset()
	c.ToolCalled("run_command", map[string]any{"command": "ls"}, "[exit 3]\n", false, time.Second)
	if got := tui.Strip(buf.String()); !strings.Contains(got, theme.Eclipse().ToolGlyphOk) {
		t.Fatalf("非 TTY 的历史路径不按退出码改失败字形, got %q", got)
	}
}
