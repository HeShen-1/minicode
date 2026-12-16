package main

// busyinput65_test.go — 忙时输入与活动反馈(#65):忙时 Enter 的入队语义
// (固定布局与 line-mode)、转轮不留空档(工具批次后起回来、line-mode 改
// 「生成中…」、问询与预打字时让位)、进度输出前先冲出流式正文。

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// 忙时 Enter = 入队:不回显(消息还没发出去),队列行说明何时发送;真正
// 发出去的那一刻才按普通提交回显,按入队顺序逐条来。
func TestBusyEnterQueuesWithoutEchoAndEchoesWhenSent(t *testing.T) {
	withTheme(t, theme.Eclipse())
	f := newAltFixture(t)
	f.box.DrawPrompt(theme.Eclipse(), "first")
	f.screen()
	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser()}
	src.history = newPromptHistory()
	f.box.KeepBox("first") // 普通提交:当场回显
	f.screen()
	if got := f.screen(); got[1] != "┃ ❯ first" {
		t.Fatalf("普通提交应回显, got %q", got[1:3])
	}
	f.box.Redraw("", 0)

	src.SetRunning(true) // agent 开始干活
	src.dispatch([]inputEvent{{Kind: evLine, Text: "later question"}})
	if n := src.QueueLen(); n != 1 {
		t.Fatalf("忙时 Enter 应入队, got %d", n)
	}
	if strings.Contains(tui.Strip(joinRows(f.tr.lines)), "later question") {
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
	if joinRows(screen[1:15]) != joinRows([]string{"┃ ❯ first", "", "", "", "", "", "", "", "", "", "", "", "", ""}) {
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
	if screen[2] != "" || screen[3] != "┃ ❯ later question" { // 与普通提交同款:新提问前留一个空行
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
	if screen[3] != "┃ ❯ later question" || screen[5] != "┃ ❯ second one" {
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
	b.DrawPrompt(theme.Eclipse(), "")
	buf.Reset()
	items := []string{strings.Repeat("很长的一条排队消息", 6), "短", "第三条", "第四条"}
	b.ShowQueue(items, 1)
	v := newVT(80, 24)
	v.feed(buf.String())
	row := v.find("已排队 4 条")
	if row < 0 {
		t.Fatalf("队列行应显示: %q", tui.Strip(buf.String()))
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
	withTheme(t, theme.Eclipse())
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
	p := &streamPrinter{w: &buf, tty: true, th: theme.Eclipse(), busy: busy}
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
	withTheme(t, theme.Eclipse())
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
	if tui.Strip(out.String()) != "" {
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
	withTheme(t, theme.Eclipse().Overlay(theme.Theme{InputFrame: "none"}))
	var out syncBuf
	src := &lineSource{out: &out, parser: newInputParser()}
	src.history = newPromptHistory()
	src.SetRunning(true)
	src.dispatch([]inputEvent{{Kind: evLine, Text: "later question"}})
	if got := tui.Strip(out.String()); !strings.Contains(got, "已排队 1 条 · 本轮结束后按序发送") {
		t.Fatalf("line-mode 入队后应留一句状态, got %q", got)
	}
	if strings.Contains(tui.Strip(out.String()), "❯ later question") {
		t.Fatal("入队时不回显成提问行")
	}
	src.dispatch([]inputEvent{{Kind: evLine, Text: "second one"}})
	if got := tui.Strip(out.String()); !strings.Contains(got, "已排队 2 条 · 本轮结束后按序发送") {
		t.Fatalf("第二条入队后状态应更新, got %q", got)
	}
	src.SetRunning(false)
	out.Reset()
	first, _ := src.DrainQueue()
	src.EchoQueued(first)
	second, _ := src.DrainQueue()
	src.EchoQueued(second)
	src.EchoQueued("   ") // 空行入队:发送时不回显
	got := tui.Strip(out.String())
	if strings.Count(got, "❯ later question") != 1 || strings.Count(got, "❯ second one") != 1 {
		t.Fatalf("发送时应各留一行提问(提示符字形 + 原文), got %q", got)
	}
	if strings.Index(got, "❯ later question") > strings.Index(got, "❯ second one") {
		t.Fatalf("按入队顺序回显, got %q", got)
	}

	// 矮屏的 line-mode(有输入框对象但不在固定布局):同样没有队列行,同样留状态。
	var bout syncBuf
	box := newInputBox(&bout, func() int { return 80 })
	src = &lineSource{out: &bout, box: box, parser: newInputParser()}
	src.history = newPromptHistory()
	src.SetRunning(true)
	src.dispatch([]inputEvent{{Kind: evLine, Text: "later question"}})
	if got := tui.Strip(bout.String()); !strings.Contains(got, "已排队 1 条 · 本轮结束后按序发送") {
		t.Fatalf("line-mode(有框对象)入队后也应留一句状态, got %q", got)
	}
}
