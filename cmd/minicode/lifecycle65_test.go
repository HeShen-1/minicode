package main

// lifecycle65_test.go — 执行生命周期与忙时输入(#65):工具行的
// 「等你确认 → 获批后执行 → 完成 / 失败 / 未执行」、权限问询驱动工具行、
// 系统提示与排队消息回显落进正文流、忙时 Enter 的入队语义、转轮不留空档。

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
)

// displayWidth 去 SGR 后的显示宽度。
func displayWidth(s string) int { return uniseg.StringWidth(ansiStrip(s)) }

// spectrum 主题的语义色(RenderToolLine/RenderToolDenied 的 SGR 里出现)。
const (
	spectrumWarn = "38;2;255;200;136"
	spectrumErr  = "38;2;255;140;172"
	spectrumOk   = "38;2;189;252;119"
)

// 同一条命令:问询挂起时写「等待确认」,批准后才是「运行中」,耗时不含等人。
func TestToolLineAwaitApproveThenRun(t *testing.T) {
	withTheme(t, theme.Spectrum())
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
	line := ansiStrip(raw)
	if line = strings.TrimSpace(line); !strings.HasPrefix(line, "✔") || !strings.Contains(line, "exit 0") || !strings.Contains(line, "1.0s") {
		t.Fatalf("耗时只算真正执行的 1s, got %q", line)
	}
	if !strings.Contains(raw, spectrumOk) {
		t.Fatalf("完成行应用 Ok 色, got %q", raw)
	}
}

// 拒绝与规则拒绝 = 未执行:失败字形、Warn 色、不显示耗时;非零退出码 =
// 执行失败:失败字形、Err 色、带耗时。绝不把失败画成成功。
func TestToolLineDeniedAndFailedStates(t *testing.T) {
	withTheme(t, theme.Spectrum())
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
	if !strings.Contains(raw, spectrumWarn) || strings.Contains(raw, spectrumErr) || strings.Contains(raw, spectrumOk) {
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
	if line = strings.TrimSpace(line); !strings.HasPrefix(line, "✖") || !strings.Contains(line, "权限拒绝") || !strings.Contains(raw, spectrumWarn) || strings.Contains(line, "ms") {
		t.Fatalf("规则拒绝应按未执行显示, got %q", raw)
	}

	// 执行了但失败(exit 3):工具层不算错误,工具行必须画成失败
	tv.Start("run_command", in)
	tv.Finish("run_command", in, "[exit 3]\nmake: *** [check] Error 1", false, 2*time.Millisecond)
	raw, line = lastRaw(), lastLine(f.tr)
	if line = strings.TrimSpace(line); !strings.HasPrefix(line, "✖") || !strings.Contains(line, "exit 3") || !strings.Contains(line, "2ms") {
		t.Fatalf("非零退出码应显示失败态与耗时, got %q", line)
	}
	if !strings.Contains(raw, spectrumErr) || strings.Contains(raw, spectrumOk) {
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
	for name, th := range map[string]theme.Theme{"spectrum": theme.Spectrum(), "phosphor": theme.Phosphor(), "paperwhite": theme.Paperwhite()} {
		in := map[string]any{"command": "rm x"}
		waiting := th.RenderToolWaiting("run_command", in)
		if plain := ansiStrip(waiting); !strings.Contains(plain, "等待确认") || strings.Contains(plain, "运行中") {
			t.Errorf("%s: 等待行 %q", name, plain)
		}
		denied := th.RenderToolDenied("run_command", in, "用户拒绝执行该命令。")
		plain := ansiStrip(denied)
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
	withTheme(t, theme.Spectrum())
	f := newAltFixture(t)
	f.box.th = theme.Spectrum()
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
	withTheme(t, theme.Spectrum())
	f := newAltFixture(t)
	f.box.DrawPrompt(theme.Spectrum(), "")
	before := f.screen()

	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser()}
	src.say("[提示] default 档「总是允许」只在本会话生效,不写入配置;要写入请切 work 档")

	if len(f.tr.lines) != 1 || !strings.Contains(ansiStrip(f.tr.lines[0]), "[提示] default 档") {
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
	line := ansiStrip(theme.Spectrum().RenderWhisper("  [提示] default 档「总是允许」只在本会话生效,不写入配置;要写入请切 work 档"))
	if w := displayWidth(line); w > 79 {
		t.Fatalf("提示宽 %d 超出 80 列正文宽度: %q", w, line)
	}
}

// 忙时 Enter = 入队:不回显(消息还没发出去),队列行说明何时发送;真正
// 发出去的那一刻才按普通提交回显,按入队顺序逐条来。
func TestBusyEnterQueuesWithoutEchoAndEchoesWhenSent(t *testing.T) {
	withTheme(t, theme.Spectrum())
	f := newAltFixture(t)
	f.box.DrawPrompt(theme.Spectrum(), "first")
	f.screen()
	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser()}
	src.history = newPromptHistory()
	f.box.KeepBox("first") // 普通提交:当场回显
	f.screen()
	if got := f.screen(); got[1] != "❯ first" {
		t.Fatalf("普通提交应回显, got %q", got[1:3])
	}
	f.box.Redraw("", 0)

	src.SetRunning(true) // agent 开始干活
	src.dispatch([]inputEvent{{Kind: evLine, Text: "later question"}})
	if n := src.QueueLen(); n != 1 {
		t.Fatalf("忙时 Enter 应入队, got %d", n)
	}
	if strings.Contains(ansiStrip(joinRows(f.tr.lines)), "later question") {
		t.Fatalf("入队不应回显到正文(此时还没发给模型): %q", f.tr.lines)
	}
	src.dispatch([]inputEvent{{Kind: evLine, Text: "second one"}})
	screen := f.screen()
	row := f.vt.find("已排队 2 条")
	if row < 15 || row > 23 {
		t.Fatalf("队列状态应显示在底部保留区, got %q", screen[15:])
	}
	if !strings.Contains(screen[row], "本轮结束后按序发送") || !strings.Contains(screen[row], "▸[1]") {
		t.Fatalf("队列行应说明已排队与本轮结束后发送: %q", screen[row])
	}
	if joinRows(screen[1:15]) != joinRows([]string{"❯ first", "", "", "", "", "", "", "", "", "", "", "", "", ""}) {
		t.Fatalf("忙时输入不得写进正文区, got %q", screen[1:4])
	}

	// 回合结束:队头作为下一问发送,这时才回显;框里的预打字不受影响
	src.parser.SetText("draft", -1)
	f.box.Redraw("draft", 5)
	f.screen()
	src.SetRunning(false)
	first, ok := src.DrainQueue()
	if !ok || first != "later question" {
		t.Fatalf("队头应是第一条, got %q %v", first, ok)
	}
	src.EchoQueued(first)
	screen = f.screen()
	if screen[2] != "" || screen[3] != "❯ later question" { // 与普通提交同款:新提问前留一个空行
		t.Fatalf("发送时应回显在正文末尾, got %q", screen[1:5])
	}
	if row := f.vt.find("❯ draft"); row < 15 { // 框里的预打字原样留在底部保留区
		t.Fatalf("回显不得覆盖框里的预打字, got %q", screen[15:])
	}
	second, ok := src.DrainQueue()
	if !ok || second != "second one" {
		t.Fatalf("队列按序消费, got %q %v", second, ok)
	}
	src.EchoQueued(second)
	screen = f.screen()
	if screen[3] != "❯ later question" || screen[5] != "❯ second one" {
		t.Fatalf("两条排队消息按入队顺序回显, got %q", screen[1:7])
	}
	if src.QueueLen() != 0 {
		t.Fatal("队列应清空")
	}
}

// 回合恰好在检查与入队之间收口:EnqueueIfRunning 落空,走普通提交。
func TestBusyEnqueueRaceFallsBackToSubmit(t *testing.T) {
	src := newDispatchSrc()
	src.running = true
	src.parser.feed([]byte("hi"))
	if src.EnqueueIfRunning("hi") != true {
		t.Fatal("忙时应入队")
	}
	src.SetRunning(false)
	if src.EnqueueIfRunning("hi") {
		t.Fatal("回合已收口:不应入队")
	}
	if src.QueueLen() != 1 {
		t.Fatalf("已入队的不受影响, got %d", src.QueueLen())
	}
}

// 队列行在 80 列内放得下,再多再长的消息也不把行撑破。
func TestQueueLineFits80Columns(t *testing.T) {
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	b.alt = &altLayout{height: 24, width: 80}
	b.DrawPrompt(theme.Spectrum(), "")
	buf.Reset()
	items := []string{strings.Repeat("很长的一条排队消息", 6), "短", "第三条", "第四条"}
	b.ShowQueue(items, 1)
	v := newVT(80, 24)
	v.feed(buf.String())
	row := v.find("已排队 4 条")
	if row < 0 {
		t.Fatalf("队列行应显示: %q", ansiStrip(buf.String()))
	}
	if w := displayWidth(v.line(row)); w > 79 {
		t.Fatalf("队列行宽 %d 超出 80 列: %q", w, v.line(row))
	}
	for _, want := range []string{"已排队 4 条", "本轮结束后按序发送", "+2", "▸[2]"} {
		if !strings.Contains(v.line(row), want) {
			t.Fatalf("队列行缺少 %q: %q", want, v.line(row))
		}
	}
}

// 工具批次收口后静默片刻,转轮起回来(模型还在想,界面不该像空闲);期间
// 任何真实输出都会取消它;回合收口后不再自己冒出来。
func TestBusySpinnerScheduleAndCancel(t *testing.T) {
	// line-mode:定时器到点起转,文案是「思考中…」
	var out syncBuf
	b := newBusySpinner(&out, true)
	b.Schedule(5 * time.Millisecond)
	waitFor(t, "静默后转轮起回来", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.on
	})
	waitFor(t, "转轮写出文案", func() bool { return strings.Contains(out.String(), "思考中") })
	b.Stop()

	// 排程被 Stop 作废:之后不再起转
	out.Reset()
	b.Schedule(20 * time.Millisecond)
	b.Stop()
	time.Sleep(60 * time.Millisecond)
	b.mu.Lock()
	on := b.on
	b.mu.Unlock()
	if on || out.String() != "" {
		t.Fatalf("Stop 应作废排程, on=%v out=%q", on, out.String())
	}

	// 已在转时排程不重复;非 TTY 恒 no-op
	b.Schedule(time.Hour)
	b.Schedule(time.Hour)
	b.mu.Lock()
	sched := b.sched
	b.mu.Unlock()
	b.Stop()
	if sched == nil {
		t.Fatal("排程应存在(随后被 Stop 取消)")
	}
	var nilOut bytes.Buffer
	quiet := newBusySpinner(&nilOut, false)
	quiet.Schedule(time.Millisecond)
	quiet.Schedule(time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	if nilOut.Len() != 0 {
		t.Fatalf("非 TTY 不应有任何输出, got %q", nilOut.String())
	}

	// alt-screen:转轮是一个账本块,追加经过锚定,落在正文区而不是输入框
	withTheme(t, theme.Spectrum())
	f := newAltFixture(t)
	fmt.Fprintln(f.tr.writer(), "  ✔ bash(go test) → exit 0")
	f.screen()
	f.buf.WriteString(at(22, 3)) // 输入框画完,光标留在底栏
	alt := newAltBusySpinner(f.tr)
	alt.Schedule(5 * time.Millisecond)
	waitFor(t, "alt 转轮块落账本", func() bool { return lineCount(f.tr) == 2 })
	screen := f.screen()
	if screen[2] != "✦ 思考中…" || screen[21] != "" {
		t.Fatalf("转轮应在正文区,底栏不动, got %q", screen[1:4])
	}
	alt.Stop()
	if lineCount(f.tr) != 1 {
		t.Fatalf("Stop 应撤掉转轮块, got %d 行", lineCount(f.tr))
	}
}

// line-mode 下正文按段落整段落屏:首段没到齐之前转轮改「生成中…」继续转,
// 不留「收到字了却像空闲」的空档;段落落屏时先让位再打印,回合收口由 REPL Stop。
func TestBusySpinnerGeneratingKeepsLineModeAlive(t *testing.T) {
	var buf syncBuf
	busy := newBusySpinner(&buf, true)
	p := &streamPrinter{w: &buf, tty: true, th: theme.Spectrum(), busy: busy}
	busy.Start()
	p.ThinkingDelta("想") // 以前:任何输出都清转轮
	p.TextDelta("段落还没到齐")
	busy.mu.Lock()
	label, on := busy.label, busy.on
	busy.mu.Unlock()
	if !on || label != "生成中…" {
		t.Fatalf("首段未到齐时转轮应改文案继续转, on=%v label=%q", on, label)
	}
	waitFor(t, "生成中写出行", func() bool { return strings.Contains(buf.String(), "生成中") })
	p.TextDelta(",现在到齐了\n\n")
	v := newVT(80, 24)
	v.feed(buf.String())
	screen := joinRows(v.text())
	if !strings.Contains(screen, "段落还没到齐,现在到齐了") {
		t.Fatalf("正文应完整落屏, got:\n%s", screen)
	}
	for _, l := range v.text() {
		if strings.Contains(l, "思考中") && !strings.Contains(l, "✦") { // 占位行是另一回事
			t.Fatalf("收到正文后转轮不该再写「思考中」, got %q", l)
		}
	}
	// 段落之后流可能还没完:转轮继续以「生成中…」转,回合收口由 REPL Stop。
	busy.mu.Lock()
	on, label = busy.on, busy.label
	busy.mu.Unlock()
	if !on || label != "生成中…" {
		t.Fatalf("段落之后转轮应继续以「生成中…」转, on=%v label=%q", on, label)
	}
	busy.Stop()
	p.Flush()

	// alt-screen:正文自己边到边画,Generating 是 no-op(不落转轮块)
	f := newAltFixture(t)
	alt := newAltBusySpinner(f.tr)
	alt.Generating()
	if len(f.tr.lines) != 0 {
		t.Fatalf("alt-screen 的 Generating 不该落块, got %q", f.tr.lines)
	}
}

// 进度输出(agent.Out)落屏前先冲出流式正文:「我先读一下文件」排在工具行
// 前面,而不是等下一问才出现在工具行后面。
func TestProgressOutFlushesStreamedTextFirst(t *testing.T) {
	withTheme(t, theme.Spectrum())
	f := newAltFixture(t)
	p := f.printer()
	chrome := &replChrome{w: f.buf, flush: p.Flush}
	out := progressOut{chrome: chrome, get: func() io.Writer { return f.tr.writer() }}

	p.TextDelta("我先读取文件。") // 同一次模型响应:正文在前
	p.TextDelta("\n")
	if _, err := out.Write([]byte("\n")); err != nil { // agent 的回合分隔
		t.Fatal(err)
	}
	f.tr.addLine("  ✔ read_file(greet.py) → print(\"hello\")", 79)
	screen := f.screen()
	if screen[1] != "我先读取文件。" || screen[3] != "  ✔ read_file(greet.py) → print(\"hello\")" {
		t.Fatalf("说明文字应在工具行之前, got %q", screen[1:5])
	}
	chrome.flush = nil
	chrome.flushText() // nil 安全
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
	for name, th := range map[string]theme.Theme{"paperwhite": theme.Paperwhite(), "phosphor": theme.Phosphor()} {
		withTheme(t, th)
		var buf bytes.Buffer
		c := replChrome{w: &buf, clock: &permClock{}}
		in := map[string]any{"command": "make check"}
		req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "make check"}

		c.PermissionAsked(req)
		c.PermissionResolved(false)
		c.ToolCalled("run_command", in, "用户拒绝执行该命令。", false, 90*time.Second)
		line := strings.TrimSpace(ansiStrip(buf.String()))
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
		if line := strings.TrimSpace(ansiStrip(buf.String())); !strings.Contains(line, "exit 0") ||
			!(strings.Contains(line, "1.0s") || strings.Contains(line, "999ms")) {
			t.Errorf("%s: 耗时应扣掉等待 %q", name, line)
		}

		buf.Reset()
		c.ToolCalled("run_command", in, "[exit 2]\n", false, 3*time.Millisecond)
		if line := strings.TrimSpace(ansiStrip(buf.String())); !strings.Contains(line, th.ToolGlyphErr) || !strings.Contains(line, "exit 2") {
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
	withTheme(t, theme.Paperwhite())
	statusTTY = false
	buf.Reset()
	c = replChrome{w: &buf, clock: &permClock{}}
	c.PermissionAsked(permission.Request{Tool: "run_command"})
	c.clock.since.Store(time.Now().Add(-8 * time.Second).UnixNano())
	c.PermissionResolved(false)
	c.ToolCalled("run_command", map[string]any{"command": "ls"}, "用户拒绝执行该命令。", false, 9*time.Second)
	if got := ansiStrip(buf.String()); !strings.Contains(got, "· 9.0s") {
		t.Fatalf("非 TTY 的历史路径不扣等待时间, got %q", got)
	}
	buf.Reset()
	c.ToolCalled("run_command", map[string]any{"command": "ls"}, "[exit 3]\n", false, time.Second)
	if got := ansiStrip(buf.String()); !strings.Contains(got, theme.Paperwhite().ToolGlyphOk) {
		t.Fatalf("非 TTY 的历史路径不按退出码改失败字形, got %q", got)
	}
}

// ---- 授权期间布局消失 / 回来(评审:锁序与空指针)----

// 等授权时窗口缩到 line-mode(transcript 被摘掉):状态照常推进、不崩;
// 布局回来按最新状态补画——不留「等待确认」的残行,也不把已完成的工具
// 画回运行中。
func TestToolLineStatesSurviveLayoutLoss(t *testing.T) {
	withTheme(t, theme.Spectrum())
	oldTTY := statusTTY
	statusTTY = true // 真实流程是 TTY:布局不在时的历史行按 TTY 口径(未执行/扣等待)
	t.Cleanup(func() { statusTTY = oldTTY })
	in := map[string]any{"command": "echo hi"}
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"}

	// 模态开着 → 布局消失 → 批准 → 布局回来 → 完成
	f := newAltFixture(t)
	tv := newToolView(f.tr, func() int { return 80 }, t.TempDir())
	tv.Start("run_command", in)
	tv.PermissionAsked(req)
	tv.SetTranscript(nil)
	tv.PermissionAsked(req) // 重复通知:无画面可改,也不重复计时
	tv.PermissionResolved(true)
	tv.SetTranscript(f.tr)
	if line := lastLine(f.tr); !strings.Contains(line, "运行中…") {
		t.Fatalf("布局回来应显示运行中,而不是过期的等待确认, got %q", line)
	}
	if !tv.Finish("run_command", in, "[exit 0]", false, time.Millisecond) {
		t.Fatal("布局在场应命中原行")
	}
	if line := strings.TrimSpace(lastLine(f.tr)); !strings.HasPrefix(line, "✔") {
		t.Fatalf("完成行 %q", line)
	}

	// 模态开着 → 布局消失 → 拒绝 → 完成(经 replChrome 走历史行)→ 布局回来:
	// 屏上只有一行,是未执行行(不是历史行 + 原来的块两行)。
	f = newAltFixture(t)
	tv = newToolView(f.tr, func() int { return 80 }, t.TempDir())
	chrome := replChrome{w: f.tr.writer(), tool: tv, clock: &permClock{}}
	tv.Start("run_command", in)
	tv.PermissionAsked(req)
	tv.SetTranscript(nil) // 真实流程里 publish 同时把 transcript 改回沿光标写
	f.tr.setAnchored(false)
	chrome.PermissionAsked(req)
	chrome.PermissionResolved(false)
	chrome.ToolCalled("run_command", in, "用户拒绝执行该命令。", false, time.Second)
	tv.SetTranscript(f.tr)
	f.tr.setAnchored(true)
	f.tr.repaint(79)
	hits := []string{}
	for _, l := range f.screen() {
		if strings.Contains(l, "echo hi") {
			hits = append(hits, strings.TrimSpace(ansiStrip(l)))
		}
	}
	if len(hits) != 1 || !strings.HasPrefix(hits[0], "✖") || !strings.Contains(hits[0], "用户拒绝") {
		t.Fatalf("布局回来应只有一行未执行行, got %q", hits)
	}
	tv.Toggle() // 历史行不是可展开的块:Ctrl-O 是 no-op,不得把 expanded 置真
	if blocks := tv.ToolBlocks(); len(blocks) != 0 {
		t.Fatalf("被撤掉的块不该再报给查看器, got %d", len(blocks))
	}

	// 模态开着 → 布局消失 → 批准并在 line-mode 里跑完 → 布局回来:同样只有
	// 一行,是完成行。
	f = newAltFixture(t)
	tv = newToolView(f.tr, func() int { return 80 }, t.TempDir())
	chrome = replChrome{w: f.tr.writer(), tool: tv, clock: &permClock{}}
	tv.Start("run_command", in)
	tv.PermissionAsked(req)
	tv.SetTranscript(nil)
	f.tr.setAnchored(false)
	chrome.PermissionResolved(true)
	chrome.ToolCalled("run_command", in, "[exit 0]", false, time.Second)
	tv.SetTranscript(f.tr)
	f.tr.setAnchored(true)
	f.tr.repaint(79)
	hits = hits[:0]
	for _, l := range f.screen() {
		if strings.Contains(l, "echo hi") {
			hits = append(hits, strings.TrimSpace(ansiStrip(l)))
		}
	}
	if len(hits) != 1 || !strings.HasPrefix(hits[0], "✔") || !strings.Contains(hits[0], "exit 0") {
		t.Fatalf("布局不在期间跑完的工具,回来应只有一行完成行, got %q", hits)
	}
}

// 权限问询跨布局切换不断线:模态开着时布局消失 → 补出文本三段式(还能答),
// ⏎ 仍是一次允许,落槌后换行;布局在落槌前回来 → 重画模态。line-mode 里
// 挂着的文本问询遇到布局出现 → 也换成模态。
func TestPermissionAskFollowsLayoutChanges(t *testing.T) {
	withTheme(t, theme.Spectrum())
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"}
	alt := &altLayout{height: 24, width: 80}

	// 模态 →(缩到 line-mode)文本三段式 → 落槌
	f := newAltFixture(t)
	f.box.th = theme.Spectrum()
	f.box.active = true
	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser()}
	if !f.box.OpenPermission(req, "命令默认逐条确认") {
		t.Fatal("固定布局应弹模态")
	}
	if rows := f.screen(); !strings.Contains(joinRows(rows[15:]), "需要确认") {
		t.Fatalf("模态应画在底部保留区, got %q", rows[15:])
	}
	// 窗口缩到 line-mode:真实流程先 ExitAlt(回到主屏、光标回到进 alt 前的位置),
	// 再 publish(setAnchored(false) + SetLayout)。这里用清屏归位模拟主屏。
	f.buf.WriteString("\x1b[2J\x1b[H")
	f.tr.setAnchored(false)
	f.box.SetLayout(nil, f.tr, 24)
	rows := f.screen()
	if row := f.vt.find("[确认] 要执行: echo hi"); row != 0 {
		t.Fatalf("模态随 alt-screen 消失后应补出文本三段式, got %q", rows[:3])
	}
	if f.box.PermissionActive() {
		t.Fatal("文本形态下不该报告模态在屏上")
	}
	src.perm = &permWait{ch: make(chan permDecision, 1)}
	src.finishPermission(true, false) // 文本形态:⏎ / y 的落槌路径
	fmt.Fprintln(f.tr.writer(), "after answer")
	rows = f.screen()
	// 文本三段式占三行(问句 / 原因 / 允许吗),落槌补的换行让后续输出从下一行
	// 行首开始;输入框不按固定布局的旧行数在这里重画(会把问句盖掉)。
	prompt, after := f.vt.find("[确认]"), f.vt.find("after answer")
	if prompt < 0 || after != prompt+3 || !strings.HasPrefix(rows[after], "after answer") {
		t.Fatalf("落槌后应补换行,后续输出另起一行(prompt=%d after=%d), got %q", prompt, after, rows[:6])
	}
	if strings.Contains(joinRows(rows[:after]), "╭") || f.box.IsActive() {
		t.Fatalf("文本形态收尾不该在问句附近重画输入框, got %q", rows[:after])
	}
	if f.box.PermissionActive() || src.permissionPending() {
		t.Fatal("落槌后问询应结束")
	}

	// 模态 → 文本三段式 →(落槌前布局回来)重画模态
	f = newAltFixture(t)
	f.box.th = theme.Spectrum()
	f.box.active = true
	f.box.OpenPermission(req, "原因甲")
	f.screen()
	f.buf.WriteString("\x1b[2J\x1b[H")
	f.tr.setAnchored(false)
	f.box.SetLayout(nil, f.tr, 24)
	if ansiStrip(f.buf.String()) == "" || !strings.Contains(ansiStrip(f.buf.String()), "[确认]") {
		t.Fatalf("布局消失时应补出文本三段式, got %q", f.buf.String())
	}
	f.screen()
	f.buf.Reset()
	f.tr.setAnchored(true)
	f.box.SetLayout(alt, f.tr, 7)
	rows = f.screen()
	if !f.box.PermissionActive() || !strings.Contains(joinRows(rows[15:]), "需要确认") {
		t.Fatalf("布局回来应重画模态, got %q", rows[15:])
	}
	if ansiStrip(f.buf.String()) != "" && strings.Contains(ansiStrip(f.buf.String()), "[确认]") {
		t.Fatalf("文本三段式只补一次, got %q", ansiStrip(f.buf.String()))
	}

	// line-mode 里挂着的文本问询 → 布局出现 → 换成模态
	f = newAltFixture(t)
	f.box.th = theme.Spectrum()
	altLess := newInputBox(f.buf, func() int { return 80 })
	altLess.th = theme.Spectrum()
	if altLess.OpenPermission(req, "原因乙") {
		t.Fatal("line-mode 不该弹模态")
	}
	if altLess.PermissionActive() {
		t.Fatal("line-mode 的问询不在屏上以模态示人")
	}
	altLess.SetLayout(alt, f.tr, 7)
	rows = f.screen()
	if !altLess.PermissionActive() || !strings.Contains(joinRows(rows[15:]), "需要确认") {
		t.Fatalf("布局出现后文本问询应换成模态, got %q", rows[15:])
	}
}

// 锁序与并发:权限状态切换(问询挂起/落槌、布局摘掉/接回)与 transcript 的
// 别的写者(正文、工具行、改窗重排、回看)同时进行。go test -race 下干净。
func TestToolLineStatesRaceWithTranscriptWriters(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf syncBuf
	tr := newTranscript(&buf, 2, 15)
	tr.setAnchored(true)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())
	in := map[string]any{"command": "echo hi"}
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"}

	const rounds = 300
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // 模拟 agent goroutine:工具开始 → 等授权 → 落槌 → 完成
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			tv.Start("run_command", in)
			tv.PermissionAsked(req)
			tv.PermissionResolved(i%2 == 0)
			tv.Finish("run_command", in, "用户拒绝执行该命令。", false, time.Millisecond)
		}
	}()
	go func() { // 模拟主 goroutine / 流式正文 / 读循环:摘挂布局、写行、重排、回看
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			tv.SetTranscript(nil)
			tv.PermissionAsked(req)
			tv.PermissionResolved(true)
			tv.SetTranscript(tr)
			fmt.Fprintf(tr.writer(), "streamed line %d\n", i)
			tr.addLine("  ✔ other(glob) → hit", 79)
			tr.reflow(60, 2, 15)
			tr.repaint(60)
			tr.scrollBy(-1)
			tr.live()
			tr.repaint(79)
		}
	}()
	wg.Wait()
	tv.mu.Lock()
	cur := tv.cur
	stale := cur != nil && (cur.awaiting || (cur.denied && cur.duration == 0))
	tv.mu.Unlock()
	if stale {
		t.Fatal("并发之后工具不应停在等待确认 / 未收口的状态")
	}
}

// line-mode(无固定布局)的两处让位:问询挂起时转轮停转(它每帧清行,会把文本
// 问句的「允许吗?」盖掉);用户在光标行预打字时转轮不画(裸回显就在那一行)。
func TestLineModeSpinnerYieldsToPromptAndTyping(t *testing.T) {
	var out syncBuf
	busy := newBusySpinner(&out, true)
	chrome := replChrome{w: &out, busy: busy, clock: &permClock{}}
	busy.Start()
	chrome.PermissionAsked(permission.Request{Tool: "run_command"})
	busy.mu.Lock()
	on := busy.on
	busy.mu.Unlock()
	if on {
		t.Fatal("问询挂起时 line-mode 转轮应停转")
	}
	out.Reset()
	time.Sleep(250 * time.Millisecond) // 超过一个转轮周期
	if ansiStrip(out.String()) != "" {
		t.Fatalf("问询挂起期间转轮不该再写任何帧, got %q", out.String())
	}

	var typed atomic.Bool // 转轮 goroutine 会并发读(生产里读的是持锁的输入缓冲)
	busy.hold = typed.Load
	busy.Start()
	waitFor(t, "转轮写出帧", func() bool { return strings.Contains(out.String(), "思考中") })
	typed.Store(true) // 用户在光标行预打字
	out.Reset()
	time.Sleep(250 * time.Millisecond)
	if strings.Contains(out.String(), "\x1b[2K") {
		t.Fatalf("预打字期间转轮不该清行盖掉回显, got %q", out.String())
	}
	typed.Store(false)
	waitFor(t, "预打字清空后转轮恢复", func() bool { return strings.Contains(out.String(), "思考中") })
	busy.Stop()
}

// 无框主题 / 矮屏(line-mode,没有队列行):忙时回车后另起一行留一句状态,发送
// 时留一行「提示符 + 原文」——排队语义同样可见,回答挨着它的问题。
func TestLineModeQueueStatusAndEcho(t *testing.T) {
	withTheme(t, theme.Paperwhite())
	var out syncBuf
	src := &lineSource{out: &out, parser: newInputParser()}
	src.history = newPromptHistory()
	src.SetRunning(true)
	src.dispatch([]inputEvent{{Kind: evLine, Text: "later question"}})
	if got := ansiStrip(out.String()); !strings.Contains(got, "已排队 1 条 · 本轮结束后按序发送") {
		t.Fatalf("line-mode 入队后应留一句状态, got %q", got)
	}
	if strings.Contains(ansiStrip(out.String()), "▏ later question") {
		t.Fatal("入队时不回显成提问行")
	}
	src.dispatch([]inputEvent{{Kind: evLine, Text: "second one"}})
	if got := ansiStrip(out.String()); !strings.Contains(got, "已排队 2 条 · 本轮结束后按序发送") {
		t.Fatalf("第二条入队后状态应更新, got %q", got)
	}
	src.SetRunning(false)
	out.Reset()
	first, _ := src.DrainQueue()
	src.EchoQueued(first)
	second, _ := src.DrainQueue()
	src.EchoQueued(second)
	src.EchoQueued("   ") // 空行入队:发送时不回显
	got := ansiStrip(out.String())
	if strings.Count(got, "▏ later question") != 1 || strings.Count(got, "▏ second one") != 1 {
		t.Fatalf("发送时应各留一行提问(提示符字形 + 原文), got %q", got)
	}
	if strings.Index(got, "▏ later question") > strings.Index(got, "▏ second one") {
		t.Fatalf("按入队顺序回显, got %q", got)
	}
}
