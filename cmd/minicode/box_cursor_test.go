package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

var sgrRe = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

// hasReverse 报告帧字节里是否带反色属性的 SGR。
func hasReverse(s string) bool {
	for _, m := range sgrRe.FindAllStringSubmatch(s, -1) {
		for _, p := range strings.Split(m[1], ";") {
			if p == "7" {
				return true
			}
		}
	}
	return false
}

// cursorRow 把一条框行的内容区取出来(去左右边框与内边距、去右侧补齐),
// 并拆出覆盖格:被反色 SGR 包住的那一个 grapheme,以及它携带的 SGR 序列。
// 覆盖格是本文件全部断言的公共缝:用户在终端上看到的「反色块里是什么字」。
func cursorRow(t *testing.T, row string) (text, cell, sgr string) {
	t.Helper()
	s := ansi.Strip(row)
	rs := []rune(s)
	if len(rs) < 4 {
		t.Fatalf("框行过短: %q", row)
	}
	text = strings.TrimRight(string(rs[2:len(rs)-2]), " ")
	loc := sgrRe.FindAllStringSubmatchIndex(row, -1)
	for i, m := range loc {
		if !hasReverse(row[m[0]:m[1]]) {
			continue
		}
		end := len(row)
		if i+1 < len(loc) {
			end = loc[i+1][0]
		}
		return text, row[m[1]:end], row[m[0]:m[1]]
	}
	return text, "", ""
}

// cursorFrame 渲染整个输入框,返回光标所在的内容行(含框)。
func cursorFrame(th theme.Theme, width int, in boxInput) (boxView, string) {
	in.drawCursor = true
	v := renderBox(th, width, in)
	return v, v.rows[1+v.curRow]
}

func assertRowWidth(t *testing.T, v boxView, width int) {
	t.Helper()
	for _, r := range v.rows {
		if w := uniseg.StringWidth(ansi.Strip(r)); w != width {
			t.Fatalf("框行宽应为 %d, got %d: %q", width, w, ansi.Strip(r))
		}
	}
}

// alt-screen 藏了终端光标(?25l),输入框必须在打字点自画一个覆盖格光标。
// 用户要求「所有主题通用」:内置主题 + 任意自定义主题(不配 cursor 令牌)
// 都必须画出来——这正是未来新主题自动有光标的保证。
func TestAltScreenDrawsCursorForEveryTheme(t *testing.T) {
	custom := theme.Plain()
	custom.Name = "custom-no-cursor-token"
	themes := map[string]theme.Theme{
		"plain": theme.Plain(), "eclipse": theme.Eclipse(),
		"daylight": theme.Daylight(), "custom": custom,
	}
	for name, th := range themes {
		for _, buf := range []string{"", "hi"} {
			var out bytes.Buffer
			b := newInputBox(&out, func() int { return 80 })
			b.alt = &altLayout{height: 30, width: 80}
			b.trans = newTranscript(&out, b.alt.regionTop(), b.alt.regionBottom())
			b.th = th
			b.active = true

			b.DrawPrompt(th, buf)
			got := out.String()
			if !hasReverse(got) {
				t.Fatalf("%s buf=%q: alt 下应画出反色覆盖格, got %q", name, buf, got)
			}
			if strings.Contains(ansi.Strip(got), "█") {
				t.Fatalf("%s buf=%q: 覆盖格不得再插入块字符, got %q", name, buf, ansi.Strip(got))
			}
		}
	}
}

// line-mode(无 alt)终端光标可见:绝不能自画,否则重影 + 破坏 plain 字节契约。
func TestLineModeDoesNotDrawCursor(t *testing.T) {
	for _, buf := range []string{"", "hi", "abcdefg"} {
		var out bytes.Buffer
		b := newInputBox(&out, func() int { return 12 })
		b.th = theme.Eclipse()
		b.active = true
		b.DrawPrompt(theme.Eclipse(), buf)
		got := out.String()
		if strings.Contains(ansi.Strip(got), "█") || hasReverse(got) {
			t.Fatalf("line-mode buf=%q 不得自画光标: %q", buf, got)
		}
	}
}

// 光标覆盖在打字点的 grapheme 上:字符位置不动、行里不出现块字符、
// 覆盖格里就是那个 grapheme(#67:用户看到的字符位置 = 提交后的位置)。
// cursor 是 rune 下标(与 boxInput.cursor 同义);内宽 = 12-4 = 8。
func TestCursorOverlaysTypingPoint(t *testing.T) {
	cases := []struct {
		name string
		buf  string
		cur  int
		text string // 光标所在内容行的可见文本(去边框/补齐)
		cell string // 覆盖格里的 grapheme
		col  int    // 覆盖格的显示列(-1 = 不断言)
	}{
		{"cursor on a", "abc", 0, "❯ abc", "a", 2},
		{"cursor on b", "abc", 1, "❯ abc", "b", 3},
		{"cursor on c", "abc", 2, "❯ abc", "c", 4},
		{"end of line", "abc", 3, "❯ abc", " ", 5},
		{"end of second line", "ab\ncd", 5, "  cd", " ", 4},
		{"start of second line", "ab\ncd", 3, "  cd", "c", 2},
		{"on CJK", "中文", 1, "❯ 中文", "文", 4},
		{"after CJK", "中文", 2, "❯ 中文", " ", 6},
		{"full line falls back", "abcdef", 6, "❯ abcdef", "f", 7},
		{"full line, cursor inside", "abcdef", 3, "❯ abcdef", "d", 5},
	}
	roundEclipse := theme.Eclipse().Overlay(theme.Theme{InputFrame: "round"})
	for _, c := range cases {
		v, row := cursorFrame(roundEclipse, 12, boxInput{buffer: c.buf, cursor: c.cur})
		text, cell, sgr := cursorRow(t, row)
		if text != c.text {
			t.Errorf("%s: 内容行应为 %q, got %q", c.name, c.text, text)
		}
		if cell != c.cell {
			t.Errorf("%s: 覆盖格应为 %q, got %q (row %q)", c.name, c.cell, cell, row)
		}
		if !hasReverse(sgr) {
			t.Errorf("%s: 覆盖格应带反色, got sgr %q", c.name, sgr)
		}
		if v.curCol != c.col {
			t.Errorf("%s: 隐藏终端光标应落在覆盖格列 %d, got %d", c.name, c.col, v.curCol)
		}
		assertRowWidth(t, v, 12)
	}
}

// 中文、emoji、组合字符:按 grapheme 整体覆盖,不劈开。
func TestCursorKeepsGraphemesWhole(t *testing.T) {
	cases := []struct {
		name, buf string
		cur       int
		cell      string
	}{
		{"CJK", "中x", 0, "中"},
		{"ZWJ emoji", "👨‍👩‍👧x", 0, "👨‍👩‍👧"},
		{"skin tone", "👍🏽x", 0, "👍🏽"},
		{"combining mark", "e\u0301x", 0, "e\u0301"},
		{"flag", "🇨🇳x", 0, "🇨🇳"},
	}
	roundEclipse := theme.Eclipse().Overlay(theme.Theme{InputFrame: "round"})
	for _, c := range cases {
		v, row := cursorFrame(roundEclipse, 40, boxInput{buffer: c.buf, cursor: c.cur})
		text, cell, _ := cursorRow(t, row)
		want := "❯ " + c.buf
		if text != want || cell != c.cell {
			t.Errorf("%s: 应为 %q 且覆盖 %q, got text=%q cell=%q (row %q)", c.name, want, c.cell, text, cell, row)
		}
		assertRowWidth(t, v, 40)
	}
}

// 逻辑行恰好写满一行、光标停在行尾(布局记 curCol == inner,下一行另有内容):
// 光标留在满行上覆盖最后一个 grapheme,不再顺延到下一行行首(那里是
// 下一个字符的位置,不是打字点)。
func TestCursorStaysOnFullRow(t *testing.T) {
	roundEclipse := theme.Eclipse().Overlay(theme.Theme{InputFrame: "round"})
	v, row := cursorFrame(roundEclipse, 12, boxInput{buffer: "abcdef\nx", cursor: 6})
	text, cell, _ := cursorRow(t, row)
	if text != "❯ abcdef" || cell != "f" {
		t.Fatalf("满行行尾光标应覆盖 f, got text=%q cell=%q", text, cell)
	}
	if v.curRow != 0 || v.curCol != 7 {
		t.Fatalf("光标应在 (0,7), got (%d,%d)", v.curRow, v.curCol)
	}
	assertRowWidth(t, v, 12)
}

// 空缓冲:提示符 + 覆盖空格 + 占位符(覆盖格不在行尾,整体比对)。
func TestCursorEmptyBuffer(t *testing.T) {
	th := theme.Eclipse().Overlay(theme.Theme{InputFrame: "round"})
	v, row := cursorFrame(th, 40, boxInput{})
	text, cell, _ := cursorRow(t, row)
	if text != "❯   "+th.Placeholder {
		t.Fatalf("空缓冲应为「提示符 + 覆盖空格 + 空格 + 占位符」, got %q", text)
	}
	if cell != " " {
		t.Fatalf("空缓冲覆盖格应为空格, got %q", cell)
	}
	assertRowWidth(t, v, 40)
	// 候选子框 / effort 数轴开着时输入行不是焦点,不画。
	for _, in := range []boxInput{
		{buffer: "abc", cursor: 1, picker: pickerState{open: true}},
		{buffer: "abc", cursor: 1, gauge: gaugeState{open: true}},
	} {
		in.drawCursor = true
		v := renderBox(th, 40, in)
		if hasReverse(strings.Join(v.rows, "")) {
			t.Fatalf("子框/数轴开着时不应画光标: %q", v.rows)
		}
	}
}

// 覆盖格配色:带色主题 = 主题色前景 + 反色;plain = 纯反色。
// 取色顺序:令牌色 → Selection → Accent。
func TestCursorColor(t *testing.T) {
	cases := []struct {
		name string
		th   theme.Theme
		sgr  string
	}{
		{"eclipse: selection", theme.Eclipse(), "\x1b[7;38;2;255;209;102m"},
		{"plain: reverse only", theme.Plain(), "\x1b[7m"},
		{"custom token color", func() theme.Theme {
			th := theme.Plain()
			th.Cursor = "█ #123456"
			return th
		}(), "\x1b[7;38;2;18;52;86m"},
		{"accent fallback", func() theme.Theme {
			th := theme.Eclipse()
			th.Selection = ""
			th.Colors.Accent = "#123456"
			return th
		}(), "\x1b[7;38;2;18;52;86m"},
	}
	for _, c := range cases {
		_, row := cursorFrame(c.th, 20, boxInput{buffer: "abc", cursor: 1})
		_, cell, sgr := cursorRow(t, row)
		if sgr != c.sgr || cell != "b" {
			t.Errorf("%s: 覆盖格应为 %q + %q, got %q + %q", c.name, c.sgr, "b", sgr, cell)
		}
	}
}

// 令牌的字形段不再渲染:主题里写什么字形,屏幕上都不出现,只有颜色生效。
func TestCursorTokenGlyphNotRendered(t *testing.T) {
	th := theme.Plain()
	th.Cursor = "▮ #123456"
	v, row := cursorFrame(th, 20, boxInput{buffer: "abc", cursor: 1})
	text, cell, _ := cursorRow(t, row)
	if text != "> abc" || cell != "b" {
		t.Fatalf("字形段不应渲染: text=%q cell=%q row=%q", text, cell, row)
	}
	if strings.Contains(ansi.Strip(strings.Join(v.rows, "")), "▮") {
		t.Fatalf("屏幕上不得出现令牌字形: %q", v.rows)
	}
}

// 覆盖格叠在已着色的片段(chip 标签)上:格内只留覆盖样式,格后原样式接回,
// 标签后半截颜色不变。
func TestCursorInsideChipLabel(t *testing.T) {
	th := theme.Eclipse().Overlay(theme.Theme{InputFrame: "round"})
	_, row := cursorFrame(th, 40, boxInput{buffer: "x[Pasted #12]y", cursor: 5})
	text, cell, _ := cursorRow(t, row)
	if text != "❯ x[Pasted #12]y" || cell != "t" {
		t.Fatalf("chip 上的覆盖格: text=%q cell=%q row=%q", text, cell, row)
	}
	i := strings.Index(row, "\x1b[7;")
	if i < 0 {
		t.Fatalf("应有覆盖格: %q", row)
	}
	after := row[i:]
	if !strings.HasPrefix(after, "\x1b[7;38;2;255;209;102mt\x1b[m\x1b[38;2;82;98;120m") {
		t.Fatalf("覆盖格后应接回 chip 的 faint 样式, got %q", after)
	}
}

// 长行软换行后光标仍在,fitTail 只补齐不截断,行宽不变。
func TestCursorOnWrappedLongLine(t *testing.T) {
	roundEclipse := theme.Eclipse().Overlay(theme.Theme{InputFrame: "round"})
	v, row := cursorFrame(roundEclipse, 12, boxInput{buffer: "abcdefgh", cursor: 8})
	text, cell, sgr := cursorRow(t, row)
	if text != "  gh" || cell != " " || !hasReverse(sgr) {
		t.Fatalf("换行后行尾应为覆盖空格, got text=%q cell=%q row=%q", text, cell, row)
	}
	assertRowWidth(t, v, 12)
	// 光标在换行后的行中:覆盖该字符。
	v, row = cursorFrame(roundEclipse, 12, boxInput{buffer: "abcdefgh", cursor: 7})
	if _, cell, _ := cursorRow(t, row); cell != "h" {
		t.Fatalf("光标在 h 前应覆盖 h, got %q", row)
	}
	assertRowWidth(t, v, 12)
}

// Validate:cursor 令牌非法值点名报错(字形段仍照旧校验,既有主题文件不受
// 「字形不再渲染」影响)。
func TestCursorTokenValidate(t *testing.T) {
	th := theme.Eclipse()
	th.Cursor = "█ #zzz"
	if err := th.Validate(); err == nil || !strings.Contains(err.Error(), "cursor") {
		t.Fatalf("非法颜色应点名 cursor, got %v", err)
	}
	th.Cursor = "█ red extra"
	if err := th.Validate(); err == nil || !strings.Contains(err.Error(), "cursor") {
		t.Fatalf("多余字段应点名, got %v", err)
	}
	th.Cursor = "█ red"
	if err := th.Validate(); err != nil {
		t.Fatalf("合法令牌不应报错: %v", err)
	}
}

// overlayCol 返回一条框行里覆盖格(反色 SGR 下画出的第一个 grapheme)的显示列
// (0 基,从行首边框算起);没有覆盖格返回 -1。
func overlayCol(row string) int {
	col, rev := 0, false
	for _, tk := range cursorTokens(row) {
		if tk.escape {
			if sgr, ok := cursorSGR(tk.s); ok {
				switch {
				case cursorSGRReset(sgr):
					rev = false
				case strings.Contains(";"+sgr+";", ";7;"):
					rev = true
				}
			}
			continue
		}
		if rev {
			return col
		}
		col += tk.w
	}
	return -1
}

// 隐藏的终端光标必须与覆盖格重合:输入法候选框跟着终端光标走(2026-11-30
// Ghostty 实测:候选框停在提示符 ❯ 上,与覆盖格分家)。draw 画完一帧后,
// 迷你终端的光标位置 = 覆盖格所在格。空缓冲是重灾区:布局记 (0,0),而
// 覆盖格画在提示符之后。
func TestAltTerminalCursorStaysOnOverlayCell(t *testing.T) {
	for _, tc := range []struct {
		name, buffer, anchor string
		cursor               int
	}{
		{"empty buffer", "", theme.Eclipse().Placeholder, 0},
		{"cursor mid-buffer", "abc", "abc", 1},
		{"wide char before cursor", "中文x", "中文x", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAltFixture(t)
			f.box.DrawPrompt(theme.Eclipse(), tc.buffer, tc.cursor)
			f.screen()
			v := renderBox(theme.Eclipse(), 79, boxInput{buffer: tc.buffer, cursor: tc.cursor, drawCursor: true})
			row := v.rows[1+v.curRow]
			wantCol := overlayCol(row)
			if wantCol < 0 {
				t.Fatalf("光标行应有覆盖格: %q", row)
			}
			wantRow := f.vt.find(tc.anchor)
			if wantRow < 0 {
				t.Fatalf("屏上应有 %q: %q", tc.anchor, f.vt.text())
			}
			if f.vt.curRow != wantRow || f.vt.curCol != wantCol {
				t.Fatalf("终端光标应在覆盖格 (行%d,列%d),got (行%d,列%d)",
					wantRow+1, wantCol+1, f.vt.curRow+1, f.vt.curCol+1)
			}
		})
	}
}
