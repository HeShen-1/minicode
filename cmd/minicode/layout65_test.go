package main

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// miniTerm 是只处理绝对定位、整行清除、SGR 与可见字符的最小最终帧模拟器。
// #65 复核要求「最终帧逐行复原」,不能再靠原始输出里搜关键字。
type miniTerm struct {
	w, h     int
	grid     [][]rune
	row, col int // 1 基
}

func newMiniTerm(w, h int) *miniTerm {
	t := &miniTerm{w: w, h: h, row: 1, col: 1}
	t.grid = make([][]rune, h)
	for i := range t.grid {
		t.grid[i] = make([]rune, w)
		for j := range t.grid[i] {
			t.grid[i][j] = ' '
		}
	}
	return t
}

func (t *miniTerm) feed(s string) {
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) {
			if s[i+1] != '[' { // 单字符 ESC(如 ?25l 之前的 ESC 已带 [)
				i += 2
				continue
			}
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j >= len(s) {
				break
			}
			seq, cmd := s[i+2:j], s[j]
			switch cmd {
			case 'H': // CSI row;col H
				parts := strings.Split(seq, ";")
				if len(parts) >= 2 {
					if r, err := strconv.Atoi(parts[0]); err == nil {
						t.row = r
					}
					if c, err := strconv.Atoi(parts[1]); err == nil {
						t.col = c
					}
				}
			case 'K': // CSI 2K 清整行
				if seq == "2" && t.row >= 1 && t.row <= t.h {
					for c := range t.grid[t.row-1] {
						t.grid[t.row-1][c] = ' '
					}
				}
			}
			i = j + 1
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '\n':
			t.row++
			t.col = 1
		case '\r':
			t.col = 1
		default:
			if t.row >= 1 && t.row <= t.h && t.col >= 1 && t.col <= t.w {
				t.grid[t.row-1][t.col-1] = r
			}
			t.col++
		}
		i += size
	}
}

// line 返回 1 基行号的可见文本(去尾部空格)。
func (t *miniTerm) line(n int) string {
	if n < 1 || n > t.h {
		return ""
	}
	return strings.TrimRight(string(t.grid[n-1]), " ")
}

// #65:80×24 下紧凑底栏只占 4 行,正文从旧几何的 14 行扩到 19 行。
func TestWideBodyGeometry65(t *testing.T) {
	old := layoutFor(80, 24)
	if got := old.bodyRows(); got != 14 {
		t.Fatalf("旧几何正文应为 14 行, got %d", got)
	}
	l := wideBodyLayout(80, 24)
	if l.bodyBottom() != 20 || l.bodyRows() != 19 {
		t.Fatalf("紧凑几何应让正文占 2..20 共 19 行, bottom=%d rows=%d", l.bodyBottom(), l.bodyRows())
	}
	if !strings.Contains(l.setup(), "\x1b[2;20r") {
		t.Fatalf("滚动区应扩到第 20 行: %q", l.setup())
	}
	// 底栏上限仍是 9 行,菜单/模态临时扩展预算不与 fd62ecd 冲突。
	if l.regionBottom() != 15 {
		t.Fatalf("底栏上限下边界应为 15, got %d", l.regionBottom())
	}
	// 窄窗仍按同一公式收缩,且至少留出可工作的正文。
	narrow := wideBodyLayout(64, 18)
	if narrow.bodyBottom() != 14 || narrow.bodyRows() != 13 {
		t.Fatalf("64×18 正文应为 2..14 共 13 行, bottom=%d rows=%d", narrow.bodyBottom(), narrow.bodyRows())
	}
}

// 单行输入紧凑:空缓冲框底对齐在 21..23,状态行落在第 24 行,
// 不再占用旧几何的 16..20 五行空白。
func TestCompactComposer65(t *testing.T) {
	withTheme(t, theme.Eclipse())
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	alt := wideBodyLayout(80, 24)
	b.alt = &alt
	b.trans = newTranscript(&buf, alt.regionTop(), alt.bodyBottom())
	b.SetStatusText("status-row")
	b.DrawPrompt(theme.Eclipse(), "")
	got := ansi.Strip(buf.String())
	if !strings.Contains(got, "status-row") {
		t.Fatalf("状态行应在框下: %q", got)
	}
	if !strings.Contains(buf.String(), at(21, 1)) || !strings.Contains(buf.String(), at(24, 1)) {
		t.Fatalf("紧凑框应落在 21..24: %q", buf.String())
	}
	// 临时扩展前,第 16..20 行属于正文,不该被框清掉。
	for r := 16; r <= 20; r++ {
		if strings.Contains(buf.String(), clearRow(r)) {
			t.Fatalf("紧凑态不该清正文第 %d 行: %q", r, buf.String())
		}
	}
}

// 菜单临时向上扩展盖住正文尾部,收起后把行还给 transcript 并重画。
func TestTransientMenuRestoresBody65(t *testing.T) {
	withTheme(t, theme.Eclipse())
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	alt := wideBodyLayout(80, 24)
	b.alt = &alt
	b.trans = newTranscript(&buf, alt.regionTop(), alt.bodyBottom())
	b.vis = altFooterRows - 2
	b.trans.writeLines([]string{"body-line"})

	buf.Reset()
	b.DrawPrompt(theme.Eclipse(), "/")
	open := buf.String()
	if b.topRow > alt.bodyBottom() || b.topRow <= alt.regionTop() {
		t.Fatalf("菜单应临时盖住正文尾部但不压顶栏, top=%d", b.topRow)
	}
	if !strings.Contains(open, at(b.topRow, 1)) {
		t.Fatalf("菜单应按扩展顶行绘制: %q", ansi.Strip(open))
	}
	// 任何情况下都不许盖住顶栏(第 1 行)。
	if strings.Contains(open, at(1, 1)) {
		t.Fatalf("菜单不得压住顶栏: %q", ansi.Strip(open))
	}

	buf.Reset()
	b.Redraw("")
	got := ansi.Strip(buf.String())
	if !strings.Contains(got, "body-line") {
		t.Fatalf("菜单收起后正文行应被重画: %q", got)
	}
	if b.topRow != 22 { // 无状态行:框 3 行底对齐在 22..24
		t.Fatalf("菜单收起后框应回到紧凑底栏, top=%d", b.topRow)
	}
	if !strings.Contains(buf.String(), at(b.topRow, 1)) {
		t.Fatalf("菜单收起后框应按新顶行绘制: %q", ansi.Strip(buf.String()))
	}
}

// 欢迎字标在首问提交后收起,只删字标块,后续块 ID 不受影响。
func TestBannerCollapse65(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	tr.writeLines([]string{"BANNER-1", "BANNER-2", "BANNER-3"})
	ids := tr.lastIDs(3)
	if len(ids) != 3 {
		t.Fatalf("应取到 3 个字标段, got %d", len(ids))
	}
	b := newInputBox(&buf, func() int { return 80 })
	alt := wideBodyLayout(80, 24)
	b.alt, b.trans = &alt, tr
	b.SetBanner(ids)
	tr.writeLines([]string{"LATER"})

	buf.Reset()
	b.CollapseBanner()
	got := ansi.Strip(buf.String())
	if strings.Contains(got, "BANNER-1") || strings.Contains(got, "BANNER-2") {
		t.Fatalf("字标应收起: %q", got)
	}
	if !strings.Contains(got, "LATER") {
		t.Fatalf("后续正文应仍在: %q", got)
	}
	if len(tr.lines) != 1 || tr.lines[0] != "LATER" {
		t.Fatalf("只应剩后续块, got %q", tr.lines)
	}
	// 二次提交 no-op。
	buf.Reset()
	b.CollapseBanner()
	if buf.Len() != 0 {
		t.Fatalf("重复收起不该写字节: %q", buf.String())
	}
	// line-mode 字标是直接打屏的历史字节,不参与收起。
	b2 := newInputBox(&buf, func() int { return 80 })
	b2.SetBanner(ids)
	b2.CollapseBanner()
	if buf.Len() != 0 {
		t.Fatal("line-mode 不该收字标")
	}
}

// 身份去重只在 TTY + alt 生效;非 TTY 与旧路径逐字节不变。
func TestIdentityDedup65(t *testing.T) {
	s := statusbar.State{
		User: "river", Host: "host", Cwd: "~/demo", Model: "demo-model",
		Mode: "default", GitBranch: "main",
	}
	oldTTY, oldFlag := statusTTY, identityInHeader
	defer func() { statusTTY, identityInHeader = oldTTY, oldFlag }()

	statusTTY = false
	identityInHeader = false
	pipe := renderStatusLineW(s, 0)
	if !strings.Contains(pipe, "~/demo") || !strings.Contains(pipe, "demo-model") {
		t.Fatalf("非 TTY 必须保留 cwd/model: %q", pipe)
	}

	statusTTY = true
	identityInHeader = true
	dedup := renderStatusLineW(s, 0)
	if strings.Contains(dedup, "~/demo") || strings.Contains(dedup, "demo-model") {
		t.Fatalf("alt 顶栏已给出目录/模型,底栏不该重复: %q", dedup)
	}
	if !strings.Contains(dedup, "river@host") || !strings.Contains(dedup, "main") {
		t.Fatalf("去重不该动其余段: %q", dedup)
	}
}

// 改窗后回看锚点仍按块定位,不因紧凑几何跳到底部。
func TestScrollbackAnchorWithWideBody65(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	for i := 0; i < 40; i++ {
		tr.writeLines([]string{"line-" + string(rune('A'+i%26))})
	}
	tr.scrollBy(-1)
	if tr.offset == 0 {
		t.Fatal("应处于回看态")
	}
	tr.reflow(60, 2, 14) // 窄窗 resize
	if tr.offset == 0 {
		t.Fatalf("改窗后应保持回看锚点, got offset=%d", tr.offset)
	}
	view := ansi.Strip(strings.Join(tr.view(60), "\n"))
	if !strings.Contains(view, "line-") {
		t.Fatalf("锚点视图应有正文: %q", view)
	}
}

// 填充满正文区并画出紧凑框的最终帧;返回可供逐行断言的模拟器。
func filledBodyFixture(t *testing.T) (*inputBox, *bytes.Buffer, *altLayout, *miniTerm) {
	t.Helper()
	withTheme(t, theme.Eclipse())
	buf := &bytes.Buffer{}
	b := newInputBox(buf, func() int { return 80 })
	alt := wideBodyLayout(80, 24)
	b.alt, b.trans = &alt, newTranscript(buf, alt.regionTop(), alt.bodyBottom())
	b.SetStatusText("status-row")
	term := newMiniTerm(80, 24)
	markers := make([]string, 0, 19)
	for i := 1; i <= 19; i++ {
		markers = append(markers, fmt.Sprintf("MARK-%02d", i)) // 正文 2..20 逐行不同
	}
	fmt.Fprint(buf, at(alt.regionTop(), 1)) // 模拟已在滚动区顶行输出
	b.trans.writeLines(markers)
	term.feed(buf.String())
	buf.Reset()
	b.DrawPrompt(theme.Eclipse(), "")
	term.feed(buf.String())
	buf.Reset()
	return b, buf, &alt, term
}

func bodyTail(term *miniTerm) []string {
	rows := make([]string, 0, 5)
	for r := 16; r <= 20; r++ {
		rows = append(rows, term.line(r))
	}
	return rows
}

// 菜单收起后最终帧的 16..20 行必须逐行复原(不能在 repaint 后又被清掉)。
func TestMenuFinalFrameRestoresBody65(t *testing.T) {
	b, buf, _, term := filledBodyFixture(t)
	want := bodyTail(term)
	b.Redraw("/", 1) // 菜单展开,盖住正文尾部
	term.feed(buf.String())
	buf.Reset()
	if !strings.Contains(term.line(16), "╭") && !strings.HasPrefix(term.line(16), "────") {
		t.Fatalf("菜单应临时覆盖正文尾部: %q", term.line(16))
	}
	b.Redraw("", 0) // 收起
	term.feed(buf.String())
	buf.Reset()
	for i, got := range bodyTail(term) {
		if got != want[i] {
			t.Fatalf("菜单收起后第 %d 行未复原: got %q want %q", 16+i, got, want[i])
		}
	}
}

// 权限模态只占自身行数,不多清上方正文;关闭后逐行复原。
func TestPermissionFinalFrameRestoresBody65(t *testing.T) {
	b, buf, _, term := filledBodyFixture(t)
	want := bodyTail(term)
	req := permission.Request{Tool: "run_command", Command: "echo hi"}
	if !b.OpenPermission(req, "命令默认逐条确认") {
		t.Fatal("alt 下应弹出权限模态")
	}
	term.feed(buf.String())
	buf.Reset()
	modalTop := b.topRow
	if modalTop <= 16 || modalTop > 20 {
		t.Fatalf("模态应只覆盖正文尾部, top=%d", modalTop)
	}
	for r := 16; r < modalTop; r++ {
		if got := term.line(r); got != want[r-16] {
			t.Fatalf("模态上方第 %d 行被多清: got %q want %q", r, got, want[r-16])
		}
	}
	b.ClosePermission()
	term.feed(buf.String())
	buf.Reset()
	for i, got := range bodyTail(term) {
		if got != want[i] {
			t.Fatalf("模态关闭后第 %d 行未复原: got %q want %q", 16+i, got, want[i])
		}
	}
}

// 队列独占一行,不覆盖输入编辑行;入队后续打字可见,移除后正文与光标复原。
func TestQueueOwnRowFinalFrame65(t *testing.T) {
	b, buf, alt, term := filledBodyFixture(t)
	want := bodyTail(term)
	b.ShowQueue([]string{"排队消息一"}, 0)
	term.feed(buf.String())
	buf.Reset()
	qRow := b.topRow + 3 // 框顶/内容/底边之后的独立队列行
	inputRow := b.topRow + 1
	// #65 状态支把行首改成「已排队 N 条 · 本轮结束后按序发送」,语义未变。
	if !strings.Contains(term.line(qRow), "已排队") {
		t.Fatalf("队列应在独占行 %d: %q", qRow, term.line(qRow))
	}
	if strings.Contains(term.line(inputRow), "已排队") {
		t.Fatalf("队列不得覆盖输入编辑行 %d: %q", inputRow, term.line(inputRow))
	}
	// 忙时继续打字:编辑行更新,队列仍在独占行。
	b.Redraw("继续编辑", 4)
	term.feed(buf.String())
	buf.Reset()
	if !strings.Contains(term.line(inputRow), "继续编辑") {
		t.Fatalf("继续打字应可见于编辑行: %q", term.line(inputRow))
	}
	if !strings.Contains(term.line(qRow), "已排队") {
		t.Fatalf("打字后队列行应仍在: %q", term.line(qRow))
	}
	// 移除队列:框回到 4 行,被临时盖住的正文逐行复原。
	b.ShowQueue(nil, 0)
	term.feed(buf.String())
	buf.Reset()
	if b.topRow != alt.bodyBottom()+1 {
		t.Fatalf("清队列后框应回到紧凑底栏, top=%d", b.topRow)
	}
	for i, got := range bodyTail(term) {
		if got != want[i] {
			t.Fatalf("清队列后第 %d 行未复原: got %q want %q", 16+i, got, want[i])
		}
	}
	if !strings.Contains(term.line(b.topRow+1), "继续编辑") {
		t.Fatalf("清队列后草稿应仍在编辑行: %q", term.line(b.topRow+1))
	}
}

// cmdOut 走动态出口:[ / Ctrl+O 切到 line-mode 后,后续命令输出落当前出口。
func TestDynamicCmdOutlet65(t *testing.T) {
	var screen, trans bytes.Buffer
	ls := newLayoutState(&screen)
	ls.set(newTranscript(&trans, 2, 20))
	r := &replScreen{state: ls}
	out := r.dynamicOut()
	fmt.Fprint(out, "alt-output")
	ls.set(nil) // leaveAlt:出口切回 fallback
	fmt.Fprint(out, "line-output")
	if trans.String() != "alt-output" || screen.String() != "line-output" {
		t.Fatalf("动态出口未跟随模式切换: trans=%q screen=%q", trans.String(), screen.String())
	}
}
