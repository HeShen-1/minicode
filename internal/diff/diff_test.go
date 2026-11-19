package diff

import (
	"strings"
	"testing"
)

func TestTextAddRemoveWithContext(t *testing.T) {
	old := "a\nb\nc\nd\ne\n"
	next := "a\nb\nC\nd\ne\n"
	got := Text(old, next)
	if !strings.Contains(got, "-c") || !strings.Contains(got, "+C") {
		t.Fatalf("应包含删除/新增行, got %q", got)
	}
	if !strings.Contains(got, " b") || !strings.Contains(got, " d") {
		t.Fatalf("应保留上下文, got %q", got)
	}
	if strings.Contains(got, "-a") || strings.Contains(got, "+e") {
		t.Fatalf("不该把未变行算进 diff, got %q", got)
	}
}

func TestTextSkipsDistantHunks(t *testing.T) {
	old := strings.Join([]string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12", "13", "14", "15", "16"}, "\n")
	next := strings.Replace(old, "1", "one", 1)
	next = strings.Replace(next, "16", "sixteen", 1)
	got := Text(old, next)
	if !strings.Contains(got, "…") {
		t.Fatalf("远隔的变更之间应有 … 跳行, got %q", got)
	}
	if !strings.Contains(got, "-1") || !strings.Contains(got, "+one") {
		t.Fatalf("首处变更缺失, got %q", got)
	}
	if !strings.Contains(got, "-16") || !strings.Contains(got, "+sixteen") {
		t.Fatalf("末处变更缺失, got %q", got)
	}
}

func TestTextSummaryForLargeInput(t *testing.T) {
	old := strings.Repeat("x\n", 2500)
	next := strings.Repeat("y\n", 2500)
	got := Text(old, next)
	if !strings.HasPrefix(got, "(已修改：") {
		t.Fatalf("超大文件退化为行数摘要, got %q", got)
	}
}

func TestTextIdenticalIsEmpty(t *testing.T) {
	if Text("same\n", "same\n") != "" {
		t.Fatal("相同内容应返回空串")
	}
}
