package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/todos"
)

func TestTodoToolWritesAndValidates(t *testing.T) {
	store := todos.NewStore()
	tool := NewTodo(store)
	out, isErr := tool.Run(context.Background(), map[string]any{
		"items": []any{
			map[string]any{"content": "one", "status": "done"},
			map[string]any{"content": "two", "status": "in_progress"},
		},
	})
	if isErr || !strings.Contains(out, "2 项") || !strings.Contains(out, "two") {
		t.Fatalf("写入结果不对: isErr=%v out=%q", isErr, out)
	}
	if active, _, total := store.Summary(); active != "two" || total != 2 {
		t.Fatalf("store 状态不对: %q total=%d", active, total)
	}
	// 非法状态点名报错,且不改 store
	out, isErr = tool.Run(context.Background(), map[string]any{
		"items": []any{map[string]any{"content": "x", "status": "bogus"}},
	})
	if !isErr || !strings.Contains(out, "status") {
		t.Fatalf("非法状态应报错: isErr=%v out=%q", isErr, out)
	}
	if _, _, total := store.Summary(); total != 2 {
		t.Fatal("非法写入不该改 store")
	}
}
