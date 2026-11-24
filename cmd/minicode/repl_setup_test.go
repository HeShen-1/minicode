package main

import (
	"errors"
	"testing"
)

// repl_setup.go 的装配失败路径曾经 panic:命名返回值被 `return nil, err`
// 抹掉后 defer 对 nil 调 close(),非法主题名等配置错误被吞成 SIGSEGV。
// setupOrCleanup 把这个模式收口:失败时先清理半成品,再对外返回 nil。
func TestSetupOrCleanupRunsCleanupOnFailure(t *testing.T) {
	boom := errors.New("主题配置: 主题 \"dark\" 不存在")
	var cleaned *int
	marker := 7
	got, err := setupOrCleanup(func() (*int, error) {
		return &marker, boom
	}, func(fe *int) { cleaned = fe })
	if !errors.Is(err, boom) {
		t.Fatalf("错误应原样透传, got %v", err)
	}
	if got != nil {
		t.Fatalf("失败时对外必须返回 nil 句柄, got %v", got)
	}
	if cleaned != &marker {
		t.Fatalf("失败时应对半成品执行清理, got %v", cleaned)
	}
}

func TestSetupOrCleanupSuccessKeepsHandle(t *testing.T) {
	marker := 7
	cleaned := false
	got, err := setupOrCleanup(func() (*int, error) { return &marker, nil }, func(*int) { cleaned = true })
	if err != nil || got != &marker {
		t.Fatalf("成功应原样返回句柄, got %v, %v", got, err)
	}
	if cleaned {
		t.Fatalf("成功路径不应执行清理(责任移交调用方)")
	}
}
