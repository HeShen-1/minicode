package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// 回归：! <cmd> 的多行输出（输出正文 + "→ exit N"）按行入账后，
// 经历 repaint/reflow（Ctrl+L、多行草稿收放、Ctrl+O 往返）不得丢失第 2 行及之后的内容。
func TestBangShellMultiLineSurvivesRepaint(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 12)
	tr.setAnchored(true)
	tr.reflow(80, 2, 12)

	shown := formatShellResult(shellResult{Command: "echo hi", Output: "line-1\nline-2", Exit: 0})
	tr.writeLines(strings.Split(shown, "\n"))

	buf.Reset()
	tr.repaint(80)
	got := tui.Strip(buf.String())
	for _, want := range []string{"line-1", "line-2", "→ exit 0"} {
		if !strings.Contains(got, want) {
			t.Fatalf("重绘后缺少 %q，输出:\n%s", want, got)
		}
	}
}

// 回归：从固定布局(alt-screen)缩窗降级到 line-mode 时，
// 1) onResize 必须先按新宽重算状态栏文本，防止旧宽状态行在窄屏折成两行；
// 2) SetLayout(nil, nil, vis) 必须清零旧 alt 框高，防止首帧 line-mode 重画上移叠出双顶边。
func TestShrinkAltToLineModeRefreshesStatusAndAvoidsGhostBorder(t *testing.T) {
	f := newMouseFixture(t, 120, 30)
	f.rs.bx = newInputBox(f.scr.writer(), f.src.Width)
	f.src.box = f.rs.bx

	st := statusbar.State{
		User:      "river",
		Host:      "river-MS-7D90",
		GitBranch: "main",
		Model:     "glm-5.4",
		Mode:      permission.ModeDefault,
		CtxWindow: 1_000_000,
	}
	updateStatus := func() {
		bw := f.src.Width() - 1
		if bw < 40 {
			bw = 40
		}
		cfg := statusbar.Config{Theme: theme.Eclipse(), TTY: true, IdentityInHeader: true}
		f.rs.bx.SetStatusText(statusbar.Render(cfg, st, bw)[0])
	}
	f.rs.onResize = updateStatus

	alt := wideBodyLayout(120, 30)
	tr := newTranscript(f.scr.writer(), alt.regionTop(), alt.bodyBottom())
	f.rs.alt, f.rs.trans = &alt, tr
	f.scr.EnterAlt(alt.regionTop(), alt.bodyBottom())
	f.rs.publish()
	updateStatus()
	f.rs.bx.DrawPrompt(theme.Eclipse(), "")

	// 缩窗到 55x12（高度不足以维持 alt-screen，退回 line-mode）
	f.buf.Reset()
	t.Cleanup(f.src.SetFixedSize(55, 12))
	f.rs.resize()

	// 1) 状态栏宽度不得超过 54 列（绝不折行）
	f.rs.bx.mu.Lock()
	statusW := uniseg.StringWidth(tui.Strip(f.rs.bx.statusText))
	statusPlain := tui.Strip(f.rs.bx.statusText)
	f.rs.bx.mu.Unlock()
	if statusW > 54 {
		t.Fatalf("缩窗到 55 列后状态栏仍宽 %d 列(>54)，会折行: %q", statusW, statusPlain)
	}

	// 2) 退回主屏后的首次 line-mode 重画，不能在第一行写框前发出上移序列(CSI n A)，
	// 否则会把主屏已有内容覆盖或叠出双顶边。
	out := f.buf.String()
	idxExit := strings.Index(out, "\x1b[?1049l")
	if idxExit < 0 {
		t.Fatalf("缩窗到 55x12 应退出 alt-screen，got %q", out)
	}
	afterExit := out[idxExit:]
	const rulePrefix = "────"
	idxTop := strings.Index(afterExit, rulePrefix)
	if idxTop < 0 {
		t.Fatalf("退出 alt-screen 后应重画 line-mode 输入区，got %q", afterExit)
	}
	beforeTop := afterExit[:idxTop]
	if strings.Contains(beforeTop, "A") && strings.Contains(beforeTop, "\x1b[") {
		t.Fatalf("退出 alt-screen 后画框前不应相对上移（会叠双顶边），前缀=%q", beforeTop)
	}
	// rule 形态有顶细线 + 底细线共 2 条（若叠双顶边会出现 3 条）
	if n := strings.Count(tui.Strip(afterExit), strings.Repeat("─", 54)); n != 2 {
		t.Fatalf("退回 line-mode 应恰有顶底两条细横线，实得 %d 条:\n%s", n, tui.Strip(afterExit))
	}
}

// 回归：方案 A（daylight + rule 框形）无左右竖边与边角，绝不出现右角错位；
// 提交回显带左竖轨 ┃。
func TestPlanARuleFrameAndDaylightTheme(t *testing.T) {
	th := theme.Daylight()
	if !th.Light || th.InputFrame != "rule" || !th.HasInputFrame() {
		t.Fatalf("Daylight 应为浅色 rule 主题: %+v", th)
	}
	v := renderBox(th, 60, boxInput{buffer: "测试输入", cursor: 4, drawCursor: true})
	if len(v.rows) != 3 {
		t.Fatalf("rule 输入区应为 3 行（顶线/内容/底线），got %d", len(v.rows))
	}
	for i, r := range v.rows {
		if strings.ContainsAny(tui.Strip(r), "╭╮╰╯│") {
			t.Fatalf("方案 A rule 第 %d 行不应出现硬边框字符: %q", i, tui.Strip(r))
		}
	}
	if w := uniseg.StringWidth(tui.Strip(v.rows[0])); w != 60 {
		t.Fatalf("顶细线宽应为 60，got %d", w)
	}
}

// 回归：固定布局下「✦ 思考中…」在正文开始或 Flush 后原地收口为耗时，不再残留进行时态。
func TestThinkingPlaceholderSettlesToDuration(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 12)
	tr.setAnchored(true)
	tr.reflow(80, 2, 12)

	p := &streamPrinter{
		w:     tr.writer(),
		tty:   true,
		th:    theme.Daylight(),
		rich:  true,
		trans: tr,
		fixed: func() bool { return true },
		width: func() int { return 80 },
	}
	p.ThinkingDelta("step 1")
	if len(tr.lines) != 1 || !strings.Contains(tui.Strip(tr.lines[0]), "思考中…") {
		t.Fatalf("思考中应显示占位，got %q", tr.lines)
	}
	p.TextDelta("完成答复")
	p.Flush()
	got := tui.Strip(tr.lines[0])
	if strings.Contains(got, "思考中…") || !strings.Contains(got, "✦ 思考 ") {
		t.Fatalf("正文开始后思考行应原地收口为耗时，got %q", got)
	}
}

// 回归：中文输入法下的全角「？」在空缓冲同样触发快捷键面板，避免误发给模型烧 token。
func TestFullwidthQuestionMarkTriggersHelp(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	evs := p.feed([]byte("？"))
	if len(evs) != 1 || evs[0].Kind != evHelp {
		t.Fatalf("空缓冲全角 ？ 应触发 evHelp，got %+v", evs)
	}
}

// 回归：模型以不带尾随 \n 的表格末行结束回答时，Flush 必须把末行并入表格整体渲染，
// 不能把最后一行拆成原始 `| ... |`。
func TestStreamPrinterFlushIncludesFinalTableRowWithoutNewline(t *testing.T) {
	var buf bytes.Buffer
	p := &streamPrinter{
		w:     &buf,
		tty:   true,
		th:    theme.Daylight(),
		width: func() int { return 80 },
	}
	p.TextDelta("| 方向 | 文件 |\n|---|---|\n| 第一行 | `a.go` |\n| 末行 | `make check` |")
	p.Flush()
	got := tui.Strip(buf.String())
	if strings.Contains(got, "| 末行 |") {
		t.Fatalf("表格末行不应被拆成原始管道符行，got:\n%s", got)
	}
	if !strings.Contains(got, "末行") || strings.Count(got, "│") < 3 {
		t.Fatalf("表格所有行都应走表格渲染对齐，got:\n%s", got)
	}
}

// 回归：流式正文（streamPrinter）与权限模态/重绘（repaintAbove）必须使用同一终端宽，
// 不能相差 1 列导致打开/关闭模态时英文词在行尾来回跳折。
func TestStreamPrinterMatchesTranscriptRepaintWidth(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 12)
	tr.setAnchored(true)
	const termW = 20
	tr.reflow(termW, 2, 12)

	p := &streamPrinter{
		w:     tr.writer(),
		tty:   true,
		th:    theme.Eclipse(),
		trans: tr,
		fixed: func() bool { return true },
		width: func() int { return termW },
	}
	p.TextDelta("12345678901234567890X")
	p.Flush()

	if tr.width != termW {
		t.Fatalf("流式定稿后 transcript 宽度应为 %d（与 repaint 一致），got %d", termW, tr.width)
	}
}

// 回归：? 键位面板与 /help 键位段按显示列宽对齐（CJK 字符占 2 列），
// 中英文键名后的说明文字起点必须完全对齐。
func TestPadKeyAlignsCJKByDisplayWidth(t *testing.T) {
	keys := []string{"Enter", "Shift+拖拽", "打字", "队列 ↑↓ / Del", "PgUp / PgDn / 滚轮"}
	wantW := uniseg.StringWidth(padKey(keys[0]))
	for _, k := range keys {
		got := uniseg.StringWidth(padKey(k))
		if got != wantW {
			t.Errorf("padKey(%q) 显示宽 = %d，want %d", k, got, wantW)
		}
	}
}

// 回归：权限模态按钮横向排布，提示文案标明「←→ 选择」。
func TestPermHintRowUsesHorizontalArrows(t *testing.T) {
	got := permHintRow(permModalInfo{})
	if !strings.Contains(got, "←→ 选择") {
		t.Fatalf("权限模态提示应包含「←→ 选择」，got %q", got)
	}
}
