package diff

import "testing"

// 文本 diff 的行号(评审修复):跳行「…」之后的行号从文本恢复不出来,
// 留空栏不给错数;@@ 头按声明的起点重新锚定两侧行号。
func TestDiffLinesFromTextNumbering(t *testing.T) {
	text := "-a\n b\n+c\n…\n d\n+e\n"
	lines := ParseText(text)
	if len(lines) != 6 {
		t.Fatalf("行数, got %d", len(lines))
	}
	// 跳行前:行号按各自侧递增。
	if lines[0].Kind != '-' || lines[0].OldNo != 1 || lines[0].NewNo != 0 {
		t.Fatalf("首行应为 old 1, got %+v", lines[0])
	}
	if lines[2].Kind != '+' || lines[2].NewNo != 2 || lines[2].OldNo != 0 {
		t.Fatalf("+ 行应为 new 2, got %+v", lines[2])
	}
	// 跳行本身是 '~' 块。
	if lines[3].Kind != '~' {
		t.Fatalf("… 应为 ~ 块, got %+v", lines[3])
	}
	// 跳行之后:行号不可推,空栏(0 = 渲染留空)。
	if lines[4].OldNo != 0 || lines[5].NewNo != 0 {
		t.Fatalf("跳行后不得给错数, got %+v %+v", lines[4], lines[5])
	}

	// @@ 头重新锚定(unified 输入)。
	lines = ParseText("@@ -10,3 +20,3 @@\n ctx\n-old\n+new\n")
	if lines[1].OldNo != 10 || lines[2].OldNo != 11 {
		t.Fatalf("@@ 应重置 old 侧起点, got %+v %+v", lines[1], lines[2])
	}
	if lines[1].NewNo != 20 || lines[3].NewNo != 21 {
		t.Fatalf("@@ 应重置 new 侧起点, got %+v %+v", lines[1], lines[3])
	}
}
