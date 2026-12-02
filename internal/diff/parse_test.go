package diff

import (
	"strings"
	"testing"
)

// #50:结构化 diff 带 hunk 头与还原的旧/新行号;Text 既有口径不变。
func TestParseHunkAndLineNumbers(t *testing.T) {
	old := "a\nb\nc\nd\ne\n"
	new := "a\nB\nc\nd\ne\n"
	lines := Parse(old, new)
	if len(lines) == 0 || lines[0].Kind != '@' || !strings.HasPrefix(lines[0].Text, "@@ -") {
		t.Fatalf("首行应是 hunk 头: %+v", lines)
	}
	var del, add bool
	for _, l := range lines {
		switch l.Kind {
		case '-':
			if l.Text != "b" || l.OldNo != 2 || l.NewNo != 0 {
				t.Fatalf("删除行号不对: %+v", l)
			}
			del = true
		case '+':
			if l.Text != "B" || l.OldNo != 0 || l.NewNo != 2 {
				t.Fatalf("新增行号不对: %+v", l)
			}
			add = true
		}
	}
	if !del || !add {
		t.Fatalf("缺增删行: %+v", lines)
	}
	if got := Text(old, new); !strings.Contains(got, "-b") || !strings.Contains(got, "+B") {
		t.Fatalf("Text 既有口径变了: %q", got)
	}
}

// #50:ParseAll 不折叠,行数 = 1(hunk)+ 全部原文行。
func TestParseAll(t *testing.T) {
	old := "a\nb\nc\n"
	new := "a\nB\nc\n"
	all := ParseAll(old, new)
	if len(all) != 5 || all[0].Kind != '@' {
		t.Fatalf("ParseAll 形状不对: %+v", all)
	}
	last := all[len(all)-1]
	if last.Kind != ' ' || last.Text != "c" || last.OldNo != 3 || last.NewNo != 3 {
		t.Fatalf("末行上下文行号不对: %+v", last)
	}
}

// #97:统计覆盖显示上限之外的 hunk,也区分相同字节、仅换行改变和超限。
func TestParseWithStats(t *testing.T) {
	gap := strings.Repeat("context\n", 12)
	old := "a\n" + gap + "b\n"
	next := "A\n" + gap + "B\n"
	longOld := strings.Repeat("x\n", 70) + gap + "last old\n"
	longNew := strings.Repeat("y\n", 70) + gap + "last new\nanother\n"
	rowLimit := strings.Repeat("x\n", 4001)
	matrixLimitOld := strings.Repeat("x\n", 2000)
	matrixLimitNew := strings.Repeat("y\n", 2000)
	// #97:两侧总行数恰在上限时,矩阵上限相同,先钉住可比较的边界。
	for _, tc := range []struct {
		name, old, new string
		want           Stats
		summary        string
		hunks          int
		last           string
	}{
		{name: "distant hunks", old: old, new: next, want: Stats{true, 2, 2, true}, hunks: 2, last: "b"},
		{name: "truncated multiple hunks", old: longOld, new: longNew, want: Stats{true, 72, 71, true}, hunks: 1, last: "…"},
		{name: "new file", new: "new\nline\n", want: Stats{true, 2, 0, true}, hunks: 1, last: "line"},
		{name: "new blank line", new: "\n", want: Stats{true, 1, 0, true}, hunks: 1},
		{name: "empty file", old: "old\n", want: Stats{true, 0, 1, true}, hunks: 1, last: "old"},
		{name: "identical", old: "same\n", new: "same\n", want: Stats{CountsKnown: true}},
		{name: "identical over budget", old: rowLimit, new: rowLimit, want: Stats{CountsKnown: true}},
		{name: "add final LF", old: "line", new: "line\n", want: Stats{Changed: true, CountsKnown: true}, summary: "(已修改：1 行 → 1 行)"},
		{name: "remove final LF", old: "line\n", new: "line", want: Stats{Changed: true, CountsKnown: true}, summary: "(已修改：1 行 → 1 行)"},
		{name: "line budget", new: rowLimit, want: Stats{Changed: true}, summary: "(已修改：0 行 → 4001 行)"},
		{name: "matrix budget boundary", old: matrixLimitOld, new: matrixLimitNew,
			want: Stats{true, 2000, 2000, true}, hunks: 1, last: "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines, got := ParseWithStats(tc.old, tc.new)
			if got != tc.want {
				t.Fatalf("stats = %+v, want %+v", got, tc.want)
			}
			if !tc.want.Changed {
				if len(lines) != 0 {
					t.Fatalf("identical input yielded diff: %+v", lines)
				}
				return
			}
			if tc.summary != "" {
				if len(lines) != 1 || lines[0] != (Line{Kind: '~', Text: tc.summary}) {
					t.Fatalf("summary = %+v, want %q", lines, tc.summary)
				}
				return
			}
			hunks := 0
			for _, line := range lines {
				if line.Kind == '@' {
					hunks++
				}
			}
			if hunks != tc.hunks || lines[len(lines)-1].Text != tc.last {
				t.Fatalf("hunks = %d, want %d; last line = %+v, want %q", hunks, tc.hunks, lines[len(lines)-1], tc.last)
			}
		})
	}
}
