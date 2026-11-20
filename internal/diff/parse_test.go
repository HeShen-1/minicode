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
