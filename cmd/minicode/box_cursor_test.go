package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/charmbracelet/x/ansi"
)

// alt-screen 藏了终端光标(?25l),输入框必须在打字点自画一个块状光标。
// 用户要求「所有主题通用」:内置四主题 + 任意自定义主题(不配 cursor 令牌)
// 都必须画出来——这正是未来新主题自动有光标的保证。
func TestAltScreenDrawsCursorForEveryTheme(t *testing.T) {
	custom := theme.Plain()
	custom.Name = "custom-no-cursor-token"
	themes := map[string]theme.Theme{
		"plain": theme.Plain(), "phosphor": theme.Phosphor(),
		"paperwhite": theme.Paperwhite(), "spectrum": theme.Spectrum(),
		"custom": custom,
	}
	for name, th := range themes {
		var out bytes.Buffer
		b := newInputBox(&out, func() int { return 80 })
		b.alt = &altLayout{height: 30, width: 80}
		b.trans = newTranscript(&out, b.alt.regionTop(), b.alt.regionBottom())
		b.th = th
		b.active = true

		b.DrawPrompt(th, "")
		plain := ansi.Strip(out.String())
		if !strings.Contains(plain, "█") && !strings.Contains(out.String(), "\x1b[7m") {
			t.Fatalf("%s: alt 下空缓冲应画出光标, got %q", name, plain)
		}

		out.Reset()
		b.DrawPrompt(th, "hi")
		plain = ansi.Strip(out.String())
		if !strings.Contains(plain, "█") && !strings.Contains(out.String(), "\x1b[7m") {
			t.Fatalf("%s: alt 下有内容也应画出光标, got %q", name, plain)
		}
	}
}

// line-mode(无 alt)终端光标可见:绝不能自画,否则重影 + 破坏 plain 字节契约。
func TestLineModeDoesNotDrawCursor(t *testing.T) {
	var out bytes.Buffer
	b := newInputBox(&out, func() int { return 80 })
	b.th = theme.Spectrum()
	b.active = true
	b.DrawPrompt(theme.Spectrum(), "")
	if strings.Contains(ansi.Strip(out.String()), "█") {
		t.Fatalf("line-mode 不得自画光标: %q", out.String())
	}
}

// 光标位置跟随插入点:字形必须落在光标列,原字符右移。
func TestCursorAtTypingPoint(t *testing.T) {
	cases := []struct {
		buf    string
		cur    int
		prefix string // 光标前的可见文本(ansi.Strip 后)
	}{
		{"", 0, "❯ █ 想做什么?"}, // 空缓冲:提示符 + 光标 + 占位符(光标不在末尾,整体比对)
		{"abc", 3, "❯ abc"},
		{"abc", 1, "❯ a"}, // 光标在 b 前
		{"中文", 1, "❯ 中"},
		{"ab\ncd", 5, "  cd"}, // 第二行行尾(cur 含 '\n' 的 rune 下标)
	}
	for _, c := range cases {
		in := boxInput{buffer: c.buf, cursor: c.cur, drawCursor: true}
		v := renderBox(theme.Spectrum(), 40, in)
		var content string
		for _, r := range v.rows {
			s := ansi.Strip(r)
			if strings.Index(s, "█") >= 0 {
				// 去左右边框与内边距(边框是宽字符,按 rune 切)+ 右侧补齐空格
				rs := []rune(s)
				content = strings.TrimRight(string(rs[2:len(rs)-2]), " ")
				break
			}
		}
		want := c.prefix
		if c.buf != "" {
			want += "█"
		}
		if !strings.HasPrefix(content, want) {
			t.Errorf("buf=%q cur=%d: 光标前应为 %q, got %q", c.buf, c.cur, want, content)
		}
	}
}

// 光标令牌:自定义字形/颜色生效;令牌空 → 回落主题色(Selection → Accent);
// plain 无色 → 反色空格块,不引入新色。
func TestCursorTokenResolution(t *testing.T) {
	g, st := cursorStyleFor(theme.Spectrum())
	if g != "█" || !strings.Contains(st.Render("x"), "\x1b[38;2;255;96;255m") {
		t.Fatalf("spectrum 应回落 Selection #FF60FF, got glyph=%q style=%q", g, st.Render("x"))
	}
	th := theme.Plain()
	th.Cursor = "▮ #123456"
	g, st = cursorStyleFor(th)
	if g != "▮" || !strings.Contains(st.Render("x"), "38;2;18;52;86") {
		t.Fatalf("令牌字形/颜色应生效, got %q %q", g, st.Render("x"))
	}
	g, st = cursorStyleFor(theme.Plain())
	if g != " " || !strings.Contains(st.Render(" "), "\x1b[7m") {
		t.Fatalf("plain 应为反色空格块, got %q %q", g, st.Render(" "))
	}
}

// 宽字符/组合字符不被劈开;行满时光标替换前一个 grapheme 仍可见。
func TestInsertCursorPreservesGraphemes(t *testing.T) {
	_, cs := cursorStyleFor(theme.Spectrum())
	got := insertCursor("\x1b[31mA\x1b[0m中文", 2, "█", cs, 40)
	if ansi.Strip(got) != "A中█文" {
		t.Fatalf("应在「中」后插入, got %q", ansi.Strip(got))
	}
	if !strings.Contains(got, "\x1b[31mA\x1b[0m") {
		t.Fatalf("SGR 序列应原样保留, got %q", got)
	}
	// 行满:inner=3,"abc" 占满,光标在行尾 → 替换 c
	got = insertCursor("abc", 3, "█", cs, 3)
	if ansi.Strip(got) != "ab█" {
		t.Fatalf("行满时光标应让位可见, got %q", ansi.Strip(got))
	}
}

// Validate:cursor 令牌非法值点名报错。
func TestCursorTokenValidate(t *testing.T) {
	th := theme.Spectrum()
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
