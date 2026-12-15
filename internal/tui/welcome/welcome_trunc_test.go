package welcome

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

// TestTruncationSeparatorBoundaries 覆盖截点落在 " · " / " +" / " ~" 边界时的修剪、
// 省略号继承前段颜色,以及无前导空格的分支末尾 "+" 不被误剪。
// 因 trimDanglingSep 会多让出至多 3 格,这些边界用例不走 tight,直接精确断言整格文本与 SGR。
func TestTruncationSeparatorBoundaries(t *testing.T) {
	th := theme.Eclipse()
	cfg := Config{Theme: th, ShowKeyHints: true, HelpKey: "?"}
	fg, faint, warn := sgr(th.Colors.Fg), sgr(th.Colors.Faint), sgr(th.Colors.Warn)

	t.Run("session separator boundary inherits Fg", func(t *testing.T) {
		// 宽 80:右栏 33,limit = 31,limit-1 = 30;「上次 · 」宽 7。
		// n = 20 恰好落在 " · " 段边界上,n = 21 / 22 截点落进 " · " 并被修剪回段边界。
		for _, n := range []int{20, 21, 22} {
			f := fullFact()
			f.Last = &Session{Summary: strings.Repeat("n", n), StartedAt: ago3h()}
			lines := Render(80, cfg, f)
			invariants(t, 80, cfg, lines)
			plain := ansi.Strip(lines[1])
			idx := strings.Index(plain, "上次")
			if idx < 0 {
				t.Fatalf("n=%d: 找不到上次格: %q", n, plain)
			}
			cell := strings.TrimRight(strings.TrimSuffix(plain[idx:], "│"), " ")
			want := "上次 · " + strings.Repeat("n", n) + "…"
			if cell != want {
				t.Fatalf("n=%d: cell=%q, want %q", n, cell, want)
			}
			// 省略号紧贴 Fg 名字:必须取 Fg 色,不得取下一段 Faint。
			if !strings.Contains(lines[1], fg+"…") || strings.Contains(lines[1], faint+"…") {
				t.Fatalf("n=%d: 省略号必须取 Fg 色而非 Faint: %q", n, lines[1])
			}
		}
	})

	t.Run("git dangling operators and literal suffix protection", func(t *testing.T) {
		leftRaw := func(line string) string {
			parts := strings.Split(line, faint+"│")
			if len(parts) < 2 {
				t.Fatalf("缺少竖边框: %q", line)
			}
			return parts[1]
		}
		leftPlain := func(line string) string {
			r := ansi.Strip(line)
			i := strings.Index(r, "│ ") + len("│ ")
			return strings.TrimRight(r[i:i+strings.Index(r[i:], "│")], " ")
		}

		// 宽 80:左栏 34,limit = 32,limit-1 = 31;「⎇ 」宽 2。
		// Branch 27 字符 + " +2" → 截点保留 "⎇ " + 27*'b' + " +" → 修剪 " +" 后剩 27*'b' + "…"。
		fPlus := fullFact()
		fPlus.Git = Git{Branch: strings.Repeat("b", 27), Added: 2, Changed: 1}
		linesPlus := Render(80, cfg, fPlus)
		invariants(t, 80, cfg, linesPlus)
		wantPlus := "⎇ " + strings.Repeat("b", 27) + "…"
		if got := leftPlain(linesPlus[1]); got != wantPlus {
			t.Fatalf("git + 悬空修剪: got %q, want %q", got, wantPlus)
		}
		lrPlus := leftRaw(linesPlus[1])
		if !strings.Contains(lrPlus, fg+"…") || strings.Contains(lrPlus, warn+"…") {
			t.Fatalf("git + 修剪后省略号必须取 Fg 而非 Warn: %q", lrPlus)
		}

		// Branch 24 字符 + " +2 ~10" (总宽 33 > 32) → 截点保留 "⎇ " + 24*'b' + " +2 ~" (31 格) → 修剪 " ~" 后剩 " +2…"。
		fTilde := fullFact()
		fTilde.Git = Git{Branch: strings.Repeat("b", 24), Added: 2, Changed: 10}
		linesTilde := Render(80, cfg, fTilde)
		invariants(t, 80, cfg, linesTilde)
		wantTilde := "⎇ " + strings.Repeat("b", 24) + " +2…"
		if got := leftPlain(linesTilde[1]); got != wantTilde {
			t.Fatalf("git ~ 悬空修剪: got %q, want %q", got, wantTilde)
		}
		lrTilde := leftRaw(linesTilde[1])
		if !strings.Contains(lrTilde, warn+"…") {
			t.Fatalf("git ~ 修剪后省略号紧贴 +2 必须取 Warn: %q", lrTilde)
		}

		// 分支名自身含末尾 "+++" (总宽 33 > 32,前无空格):截点保留 "⎇ " + 28*'b' + "+" (31 格) → "+" 属于值本身,不得被误剪。
		fLit := fullFact()
		fLit.Git = Git{Branch: strings.Repeat("b", 28) + "+++"}
		linesLit := Render(80, cfg, fLit)
		invariants(t, 80, cfg, linesLit)
		wantLit := "⎇ " + strings.Repeat("b", 28) + "+…"
		if got := leftPlain(linesLit[1]); got != wantLit {
			t.Fatalf("分支名末尾 + 不该被误剪: got %q, want %q", got, wantLit)
		}
	})
}
