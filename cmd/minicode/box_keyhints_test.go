package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

// hintFrame #71 输入框底边框键位提示的公共缝:alt-screen 下整帧写进终端的
// 字节 → vt 屏幕文本。返回屏幕各行(空行已去);buffer 缺省为空,光标在
// 缓冲末尾。
func hintFrame(t *testing.T, width int, keyHints bool, buffer ...string) []string {
	t.Helper()
	buf := ""
	if len(buffer) > 0 {
		buf = buffer[0]
	}
	return hintFrameAt(t, width, keyHints, buf, len([]rune(buf)))
}

// hintFrameAt 同 hintFrame,光标位置(rune 下标)由调用方指定。
func hintFrameAt(t *testing.T, width int, keyHints bool, buffer string, cursor int) []string {
	t.Helper()
	var out bytes.Buffer
	b := newInputBox(&out, func() int { return width })
	b.alt = &altLayout{height: 24, width: width}
	b.th = theme.Spectrum()
	b.active = true
	b.SetKeyHints(keyHints)
	b.DrawPrompt(theme.Spectrum(), buffer, cursor)
	v := newVT(width, 24)
	v.feed(out.String())
	var lines []string
	for _, l := range v.text() {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

func hintCount(bottom string) (n int, present [4]bool) {
	for i, k := range []string{"键位面板", "切换档位", "工具输出", "选字"} {
		if strings.Contains(bottom, k) {
			present[i] = true
			n++
		}
	}
	return n, present
}

// 80 列:底边框右端四条齐全,输入框仍 3 行(顶边 / 内容 / 底边)。
func TestBorderHintsAllFourAt80(t *testing.T) {
	lines := hintFrame(t, 80, true)
	if len(lines) != 3 {
		t.Fatalf("输入框应仍为 3 行, got %d: %q", len(lines), lines)
	}
	bot := lines[len(lines)-1]
	want := "? 键位面板  Shift+Tab 切换档位  Ctrl-O 工具输出  Shift+拖拽 选字 ╯"
	if !strings.HasSuffix(bot, want) {
		t.Fatalf("底边框右端应含四条提示, got %q", bot)
	}
	if w := uniseg.StringWidth(bot); w != 79 {
		t.Fatalf("底边框宽应为 79, got %d", w)
	}
}

// 越窄越少:从右往左整条省略,留下的永远是最左几条,行宽不变;阈值宽度上
// 左角与提示之间仍留一格横线。框宽下限 40(usable 钳位),所以前两条
// (键位面板、切换档位)始终显示,最右的「选字」最先被省掉。
func TestBorderHintsElideRightToLeft(t *testing.T) {
	cases := []struct{ width, want int }{
		{80, 4}, {70, 4}, {69, 3}, {53, 3}, {52, 2}, {41, 2},
	}
	for _, c := range cases {
		lines := hintFrame(t, c.width, true)
		if len(lines) != 3 {
			t.Fatalf("width %d: 省略不得改变行数, got %d: %q", c.width, len(lines), lines)
		}
		bot := lines[len(lines)-1]
		n, present := hintCount(bot)
		if n != c.want {
			t.Fatalf("width %d: 应剩 %d 条提示, got %d: %q", c.width, c.want, n, bot)
		}
		for i, on := range present {
			if on != (i < c.want) {
				t.Fatalf("width %d: 应保留最左 %d 条, got %q", c.width, c.want, bot)
			}
		}
		if w := uniseg.StringWidth(bot); w != c.width-1 {
			t.Fatalf("width %d: 底边框宽应不变, got %d", c.width, w)
		}
		if !strings.HasPrefix(bot, "╰─") || !strings.HasSuffix(bot, " ╯") {
			t.Fatalf("width %d: 左角应留横线、右角前留空格, got %q", c.width, bot)
		}
	}
}

// 内容溢出时底边右角前有 … 标记(光标在首行、下方还有内容时):它占一格,
// 提示预算随之减一(阈值宽度上少一条);… 仍在最右,左侧横线照旧保留。
func TestBorderHintsWithOverflowMarker(t *testing.T) {
	long := strings.Repeat("行\n", 11) + "行" // 12 行内容,超出底部保留区的开窗上限
	for _, c := range []struct {
		width int
		want  string
	}{
		{71, "Shift+拖拽 选字 …╯"},
		{70, "Ctrl-O 工具输出 …╯"},
	} {
		lines := hintFrameAt(t, c.width, true, long, 0)
		bot := lines[len(lines)-1]
		if !strings.HasPrefix(bot, "╰─") || !strings.HasSuffix(bot, c.want) {
			t.Fatalf("width %d: 底边框应以 %q 结尾且左角留横线, got %q", c.width, c.want, bot)
		}
	}
}

// show_key_hints=false → 纯横线;line-mode(非固定布局)下开关为开也不显示。
func TestBorderHintsOffAndLineMode(t *testing.T) {
	lines := hintFrame(t, 80, false)
	if n, _ := hintCount(lines[len(lines)-1]); n != 0 {
		t.Fatalf("show_key_hints=false 应为纯横线底边框, got %q", lines[len(lines)-1])
	}
	var out bytes.Buffer
	b := newInputBox(&out, func() int { return 80 })
	b.th = theme.Spectrum()
	b.active = true
	b.SetKeyHints(true)
	b.DrawPrompt(theme.Spectrum(), "")
	if s := ansi.Strip(out.String()); strings.Contains(s, "键位面板") || strings.Contains(s, "选字") {
		t.Fatalf("line-mode 不得出现键位提示: %q", s)
	}
}

// 提示只改底边框一行:顶边与内容行逐行相同,正文行数不变。
func TestBorderHintsOnlyTouchBottomBorder(t *testing.T) {
	on, off := hintFrame(t, 80, true), hintFrame(t, 80, false)
	if len(on) != len(off) {
		t.Fatalf("开关提示不得改变行数: on=%d off=%d", len(on), len(off))
	}
	for i := 0; i < len(on)-1; i++ {
		if on[i] != off[i] {
			t.Fatalf("第 %d 行不应受影响:\n%s\n%s", i, on[i], off[i])
		}
	}
}

// 提示与横线同在边框色里:横线段与提示段带同一个边框色 SGR(不另起强调色)。
func TestBorderHintsUseBorderColor(t *testing.T) {
	var out bytes.Buffer
	b := newInputBox(&out, func() int { return 80 })
	b.alt = &altLayout{height: 24, width: 80}
	b.th = theme.Spectrum()
	b.active = true
	b.SetKeyHints(true)
	b.DrawPrompt(theme.Spectrum(), "")
	raw := out.String()
	i := strings.Index(raw, "键位面板")
	if i < 0 {
		t.Fatalf("应有提示: %q", ansi.Strip(raw))
	}
	corner := strings.LastIndex(raw[:i], "╰")
	start := strings.LastIndex(raw[:corner], "\x1b[")
	segs := sgrRe.FindAllStringSubmatch(raw[start:i], -1)
	if len(segs) != 1 || !strings.Contains(segs[0][0], "38;") {
		t.Fatalf("横线与提示应同在一个边框色 SGR 内, got %q", segs)
	}
	if !strings.HasPrefix(ansi.Strip(raw[start:i]), "╰") {
		t.Fatalf("提示应嵌在底边框行内: %q", ansi.Strip(raw[start:i]))
	}
}

// [keys] 改绑后提示显示改后的键(#71);没改的照旧。
func TestBorderHintsFollowKeyConfig(t *testing.T) {
	saved := keyLabelSwaps
	defer func() { keyLabelSwaps = saved }()
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	toml := "[keys]\nhelp = \"ctrl+h\"\ntool_view = \"alt+o\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".minicode.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadKeyActions(); err != nil {
		t.Fatal(err)
	}
	lines := hintFrame(t, 80, true)
	bot := lines[len(lines)-1]
	want := "Ctrl-H 键位面板  Shift+Tab 切换档位  Alt-O 工具输出  Shift+拖拽 选字 ╯"
	if !strings.HasSuffix(bot, want) {
		t.Fatalf("提示应跟随 [keys] 改绑, got %q", bot)
	}
}

// 键名按 action 精确取(#71 评审):complete 改绑成 Ctrl-N 不得把「Shift+Tab」
// 里的 Tab 一并换掉;mode 自己改绑了才跟着变。
func TestBorderHintsKeyIsExactPerAction(t *testing.T) {
	saved := keyLabelSwaps
	defer func() { keyLabelSwaps = saved }()
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	load := func(toml string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".minicode.toml"), []byte(toml), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadKeyActions(); err != nil {
			t.Fatal(err)
		}
		lines := hintFrame(t, 80, true)
		return lines[len(lines)-1]
	}
	bot := load("[keys]\ncomplete = \"ctrl+n\"\n")
	if !strings.Contains(bot, "Shift+Tab 切换档位") || strings.Contains(bot, "Ctrl-N") {
		t.Fatalf("complete 改绑不得波及档位键名, got %q", bot)
	}
	bot = load("[keys]\ncomplete = \"ctrl+n\"\nmode = \"alt+m\"\n")
	if !strings.Contains(bot, "Alt-M 切换档位") || strings.Contains(bot, "Shift+Tab 切换档位") {
		t.Fatalf("mode 改绑后提示应显示改后的键, got %q", bot)
	}
}

// ? 面板与 /help 同源于键位表:都列出不可改绑的「Shift+拖拽 选字(固定布局)」。
func TestKeyTableListsShiftDragSelection(t *testing.T) {
	old := statusTheme
	statusTheme = theme.Plain()
	defer func() { statusTheme = old }()
	// 键名与说明之间是列对齐填充,断言按「同一行、键名在前、说明在后」。
	hasRow := func(s string) bool {
		for _, l := range strings.Split(s, "\n") {
			if f := strings.Fields(l); len(f) == 2 && f[0] == "Shift+拖拽" && f[1] == "选字(固定布局)" {
				return true
			}
		}
		return false
	}
	if panel := ansi.Strip(strings.Join(keyPanelLines(), "\n")); !hasRow(panel) {
		t.Fatalf("? 面板应含 Shift+拖拽 选字(固定布局), got %q", panel)
	}
	if help := strings.Join(helpKeyLines(), "\n"); !hasRow(help) {
		t.Fatalf("/help 键位段应含 Shift+拖拽 选字(固定布局), got %q", help)
	}
}
