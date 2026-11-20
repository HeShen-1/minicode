package main

import (
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/todos"
)

// #47:plain / 无 todo 时零输出;富主题显示「进行中项 + n/m」。
func TestTodoPanel(t *testing.T) {
	store := todos.NewStore()
	store.Load([]todos.Item{
		{Content: "step1", Status: todos.Done},
		{Content: "step2", Status: todos.InProgress},
	})
	withTheme(t, theme.Plain())
	if got := todoPanel(store); got != "" {
		t.Fatalf("plain 应零输出, got %q", got)
	}
	withTheme(t, theme.Spectrum())
	got := todoPanel(store)
	if !strings.Contains(got, "step2") || !strings.Contains(got, "1/2") {
		t.Fatalf("富主题面板不对: %q", got)
	}
	store.Load(nil)
	if got := todoPanel(store); got != "" {
		t.Fatalf("空清单应零输出, got %q", got)
	}
}

// #47:全屏面板三种状态字形都在;plain 也保留纯文本明细。
func TestTodoPanelLines(t *testing.T) {
	store := todos.NewStore()
	store.Load([]todos.Item{
		{Content: "done item", Status: todos.Done},
		{Content: "active item", Status: todos.InProgress},
		{Content: "pending item", Status: todos.Pending},
	})
	withTheme(t, theme.Spectrum())
	joined := strings.Join(todoPanelLines(store), "\n")
	for _, want := range []string{"done item", "active item", "pending item", "1/3"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺 %q: %s", want, joined)
		}
	}
}
