package toolcard

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// 组件缝(#88):工具卡的测试只经显式入参(Config + State)渲染并断言,不读
// 不写任何包级变量——主题与链接开关都在 Config 里给,不需要 withTheme /
// setLinkContext 那套手工换全局。断言去色文本与状态字形的 SGR 颜色,不逐
// 字节(逐字节等价由宿主侧的既有断言、差分语料、黄金帧与实机帧作证,#87)。

// spectrumCfg 固定用 spectrum 主题、链接关闭的 Config。
func spectrumCfg() Config { return Config{Theme: theme.Spectrum()} }

// sgr 把主题的 "#RRGGBB" 变成 lipgloss 实际发出的前景色参数,用来断言
// 状态字形 / 轨道用的正是主题的那一级颜色。
func sgr(hex string) string {
	v, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	return fmt.Sprintf("38;2;%d;%d;%d", v>>16&0xff, v>>8&0xff, v&0xff)
}

func TestDiffSummary(t *testing.T) {
	cfg := spectrumCfg()
	st := State{Name: "edit_file", Input: map[string]any{"path": "a.go"},
		Preview: "替换 1 处 · ", Duration: 12 * time.Millisecond,
		DiffStats: DiffStats{Changed: true, Added: 2, Removed: 1, CountsKnown: true}}
	line := DoneLine(cfg, st)
	if !strings.Contains(tui.Strip(line), "替换 1 处 · +2 -1 · 12ms") ||
		!strings.Contains(line, sgr(cfg.Theme.DiffAdd)+"m+2") ||
		!strings.Contains(line, sgr(cfg.Theme.DiffDel)+"m-1") {
		t.Fatalf("completed title lost the summary or its foreground: %q", line)
	}
	for _, alter := range []func(*Config, *State){
		func(c *Config, _ *State) { c.Theme = theme.Plain() },
		func(_ *Config, s *State) { s.IsErr = true },
		func(_ *Config, s *State) { s.Denied = true },
		func(_ *Config, s *State) { s.DiffStats.CountsKnown = false },
		func(_ *Config, s *State) { s.DiffStats.Added, s.DiffStats.Removed = 0, 0 },
	} {
		testCfg, testState := cfg, st
		alter(&testCfg, &testState)
		if got := tui.Strip(DoneLine(testCfg, testState)); strings.Contains(got, "+2 -1") || strings.Contains(got, "+0 -0") {
			t.Errorf("unexpected diff summary: %q", got)
		}
	}
}

// 标题行的分支顺序(#65 生命周期):等待确认 → 未执行 → 运行中 → 完成行;
// 拒绝态排在耗时之前,绝不按完成态画成带耗时的成功行。Denied && Duration == 0
// 是真实可达的状态(PermissionResolved(false) 之后、Finish 之前):必须画成
// 拒绝行,不能落进「耗时为 0 = 运行中」分支。
func TestTitleBranches(t *testing.T) {
	cfg := spectrumCfg()
	th := cfg.Theme
	sleep := map[string]any{"command": "sleep 2"}
	cases := []struct {
		name  string
		st    State
		want  string // 去色后的整行
		glyph string
		color string // 状态字形应着的主题色
	}{
		{"awaiting", State{Name: "run_command", Input: sleep, Awaiting: true},
			"  ◐ bash(sleep 2) → 等待确认(尚未执行)…", "◐", th.Colors.Warn},
		{"denied", State{Name: "run_command", Input: map[string]any{"command": "rm -rf /tmp/x"}, Denied: true,
			Preview: "用户拒绝执行该命令。", Duration: 90 * time.Second},
			"  ✖ bash(rm -rf /tmp/x) → 用户拒绝执行该命令。", "✖", th.Colors.Warn},
		{"denied-zero-duration", State{Name: "run_command", Input: map[string]any{"command": "rm -rf /tmp/x"}, Denied: true,
			Preview: "用户拒绝执行该命令。"},
			"  ✖ bash(rm -rf /tmp/x) → 用户拒绝执行该命令。", "✖", th.Colors.Warn},
		{"running", State{Name: "run_command", Input: sleep},
			"  ◐ bash(sleep 2) → 运行中…", "◐", th.Colors.Warn},
		{"done-ok", State{Name: "run_command", Input: sleep, Preview: "[exit 0]\nhello\nworld",
			Output: "hello\nworld\n", Duration: 1500 * time.Millisecond},
			"  ✔ bash(sleep 2) → exit 0 · hello · 1.5s ▸", "✔", th.Colors.Ok},
		{"done-failed", State{Name: "run_command", Input: sleep, Preview: "[exit 3]\nboom",
			IsErr: true, Duration: 700 * time.Millisecond},
			"  ✖ bash(sleep 2) → exit 3 · boom · 700ms", "✖", th.Colors.Err},
	}
	for _, c := range cases {
		raw := Title(cfg, c.st)
		if got := tui.Strip(raw); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
		// 颜色紧跟在字形之前:着色的正是状态字形,不是别处碰巧出现的同色。
		if !strings.Contains(raw, "\x1b["+sgr(c.color)+"m"+c.glyph) {
			t.Errorf("%s: 状态字形 %q 应着主题色 %s, got %q", c.name, c.glyph, c.color, raw)
		}
	}
}

// 箭头只在有明细时出现:▸ 可展开 / ▾ 已展开;没有明细就没有箭头。
func TestTitleArrow(t *testing.T) {
	cfg := spectrumCfg()
	done := State{Name: "read_file", Input: map[string]any{"path": "notes.txt"}, Preview: "line1\nline2",
		Duration: time.Millisecond, Output: "l1\nl2\n"}
	blank, failed := done, done
	blank.Output = "  \n\t"
	failed = State{Name: "edit_file", Input: map[string]any{"path": "a.txt"}, Preview: "错误", IsErr: true, Duration: time.Millisecond}
	cases := []struct {
		name string
		st   State
		want string
	}{
		{"collapsed", done, "  ✔ read_file(notes.txt) → line1 · 1ms ▸"},
		{"expanded", func() State { s := done; s.Expanded = true; return s }(), "  ✔ read_file(notes.txt) → line1 · 1ms ▾"},
		{"blank-output", blank, "  ✔ read_file(notes.txt) → line1 · 1ms"},
		{"failed-edit", failed, "  ✖ edit_file(a.txt) → 错误 · 1ms"},
	}
	for _, c := range cases {
		if got := tui.Strip(Title(cfg, c.st)); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	// 箭头用主题的 Dim 色。
	if raw := Title(cfg, done); !strings.Contains(raw, "\x1b["+sgr(cfg.Theme.Colors.Dim)+"m ▸") {
		t.Errorf("箭头应用 Dim 色, got %q", raw)
	}
}

// DoneLine 是不带箭头的完成行(宿主存进历史,明细被淘汰时用它收回箭头);
// Title 的完成分支 = DoneLine + 箭头,展开只换箭头、完成行本身不变。
func TestDoneLineHasNoArrow(t *testing.T) {
	cfg := spectrumCfg()
	st := State{Name: "run_command", Input: map[string]any{"command": "ls"}, Preview: "[exit 0]\nhi\n",
		Output: "hi\n", Duration: 2 * time.Second}
	done := DoneLine(cfg, st)
	if got := tui.Strip(done); got != "  ✔ bash(ls) → exit 0 · hi · 2.0s" {
		t.Fatalf("完成行:\n got %q", got)
	}
	if !strings.HasPrefix(Title(cfg, st), done) || !strings.HasSuffix(tui.Strip(Title(cfg, st)), " ▸") {
		t.Fatalf("Title 的完成分支应是 DoneLine + ▸:\n done %q\n title %q", done, Title(cfg, st))
	}
	st.Expanded = true
	if !strings.HasPrefix(Title(cfg, st), done) || !strings.HasSuffix(tui.Strip(Title(cfg, st)), " ▾") {
		t.Fatalf("展开后应是 DoneLine + ▾:\n done %q\n title %q", done, Title(cfg, st))
	}
}

// StreamingTitle:入参链接化、chunk 不链接化,运行字形、没有耗时。没有耗时
// 就没有分隔符:#85 之前主题把带样式的空耗时留在行尾,只剩一对 SGR 和悬空
// 的 " · ";修在主题层(RenderToolLine),这里钉住修后的整行。
func TestStreamingTitleNoDanglingSeparator(t *testing.T) {
	in := map[string]any{"command": "cat a.go"}
	raw := StreamingTitle(Config{Theme: theme.Spectrum(), Links: true, LinkBase: "/proj"}, "run_command", in, "see b.go")
	if got := tui.Strip(raw); got != "  ◐ bash(cat a.go) → see b.go" {
		t.Fatalf("#85:流式行不该留悬空分隔符、应用运行字形, got %q", got)
	}
	// 原始行以 chunk 的样式复位收尾:后面既没有多余的 SGR 对,也没有分隔符。
	if !strings.HasSuffix(raw, "see b.go\x1b[m") {
		t.Errorf("#85:原始行应以 chunk + 复位收尾, got %q", raw)
	}
	if !strings.Contains(raw, "\x1b]8;;file:///proj/a.go\x1b\\") {
		t.Errorf("入参里的路径应链接化, got %q", raw)
	}
	if strings.Contains(raw, "file:///proj/b.go") {
		t.Errorf("chunk 不该链接化, got %q", raw)
	}
	plain := StreamingTitle(spectrumCfg(), "run_command", in, "see b.go")
	if strings.Contains(plain, "\x1b]8;;") {
		t.Errorf("链接关闭时不该有 OSC 8, got %q", plain)
	}
}

// HasDetails:write/edit 的四种情形,其余工具按输出是否有内容。
func TestHasDetails(t *testing.T) {
	changed := Diff{OldKnown: true, NewKnown: true, Old: "a\n", New: "b\n"}
	same := Diff{OldKnown: true, NewKnown: true, Old: "a\n", New: "a\n"}
	cases := []struct {
		name string
		st   State
		want bool
	}{
		{"edit-err", State{Name: "edit_file", IsErr: true, Diff: changed}, false},
		{"edit-not-ready", State{Name: "edit_file"}, true},
		{"edit-ready-changed", State{Name: "edit_file", Diff: changed}, true},
		{"edit-ready-unchanged", State{Name: "write_file", Diff: same}, false},
		{"output-absent", State{Name: "grep"}, false},
		{"output-blank", State{Name: "read_file", Output: " \n\t"}, false},
		{"output-present", State{Name: "read_file", Output: "x\n"}, true},
	}
	for _, c := range cases {
		if got := HasDetails(c.st); got != c.want {
			t.Errorf("%s: HasDetails = %v, want %v", c.name, got, c.want)
		}
	}
}

// Details:降级行、diff 轨道与 30 行截断、输出轨道、输出里的 ANSI 剥掉。
func TestDetails(t *testing.T) {
	cfg := spectrumCfg()
	ready := Diff{OldKnown: true, NewKnown: true}
	withLines := func(lines ...string) Diff { d := ready; d.Lines = lines; return d }
	cases := []struct {
		name string
		st   State
		want []string // 去色后的明细;nil = 没有可展开内容
	}{
		{"degrade", State{Name: "edit_file"}, []string{"  └─ 仅预览:文件过大,未生成 diff"}},
		{"diff-rails", State{Name: "edit_file", Diff: withLines("-old", "+new", " ctx")},
			[]string{"  └─ -old", "     +new", "      ctx"}},
		{"diff-capped", State{Name: "edit_file", Diff: withLines(repeat("+x", 80)...)}, capped("+x")},
		{"diff-empty", State{Name: "edit_file", Diff: ready}, nil},
		{"edit-err", State{Name: "edit_file", IsErr: true, Diff: ready}, nil},
		{"output-rails", State{Name: "read_file", Output: "l1\nl2\nl3\n"}, []string{"  └─ l1", "     l2", "     l3"}},
		{"output-capped", State{Name: "grep", Output: strings.Repeat("line\n", 80)}, capped("line")},
		{"output-ansi-stripped", State{Name: "read_file", Output: "\x1b[31mred\x1b[0m\n"}, []string{"  └─ red"}},
		{"output-blank", State{Name: "read_file", Output: " \n"}, nil},
	}
	for _, c := range cases {
		got := Details(cfg, c.st)
		if len(got) != len(c.want) {
			t.Errorf("%s: %d 行, want %d", c.name, len(got), len(c.want))
			continue
		}
		for i := range got {
			if s := tui.Strip(got[i]); s != c.want[i] {
				t.Errorf("%s[%d]: got %q, want %q", c.name, i, s, c.want[i])
			}
		}
	}
	// 截断标记与轨道都着主题的 Dim 色。
	cappedLines := Details(cfg, State{Name: "grep", Output: strings.Repeat("line\n", 80)})
	if last := cappedLines[len(cappedLines)-1]; !strings.Contains(last, "\x1b["+sgr(cfg.Theme.Colors.Dim)+"m  …") {
		t.Errorf("末行应是 Dim 色的省略号, got %q", last)
	}
	if !strings.Contains(cappedLines[0], sgr(cfg.Theme.Colors.Dim)) {
		t.Errorf("轨道应用 Dim 色, got %q", cappedLines[0])
	}
}

// repeat 生成 n 行同文;capped 是它们经明细截断后的期望:首行树轨、到第 30
// 行为止、末行 Dim 色的省略号。
func repeat(text string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = text
	}
	return out
}

// capped 用字面量 30 钉住规格的截断边界(#87「30 行截断」),不引用实现里的
// detailMaxLines:否则上限一改期望跟着漂,这条断言就钉不住 30 了。
func capped(text string) []string {
	out := []string{"  └─ " + text}
	for i := 1; i < 30; i++ {
		out = append(out, "     "+text)
	}
	return append(out, "  …")
}

// #65 组合:真实输出短预览只在工具卡的完成行拼装;主题层与显式主题的管道
// 仍用 firstLine("exit N"),不能把所有管道都改成带输出。随迁自 cmd/minicode/
// toolview_test.go(#88),期望不变。
func TestTTYToolPreviewScope(t *testing.T) {
	cmd := State{Name: "run_command", Preview: "[exit 0]\nhello\nworld"}
	if got := preview(cmd); got != "exit 0 · hello" {
		t.Fatalf("命令应拼首条真实输出: %q", got)
	}
	empty := State{Name: "run_command", Preview: "[exit 0]\n"}
	if got := preview(empty); got != "exit 0" {
		t.Fatalf("空输出不该拼悬空预览: %q", got)
	}
	read := State{Name: "read_file", Preview: "line1\nline2"}
	if got := preview(read); got != read.Preview {
		t.Fatalf("非命令工具维持原预览: %q", got)
	}
	// 主题层(含显式主题的管道路径)只取首行,不带真实输出。
	pipe := tui.Strip(theme.Spectrum().RenderToolLine("run_command",
		map[string]any{"command": "python3 greet.py"}, "[exit 0]\nhello", false, time.Millisecond))

	if !strings.Contains(pipe, "exit 0") || strings.Contains(pipe, "hello") {
		t.Fatalf("管道工具行不该带真实输出预览: %q", pipe)
	}
}
