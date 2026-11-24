package main

import "testing"

// #61:提示行点名窗口与阈值,数字直接取 agent 包常量——两处不漂移。
func TestLoopDetectedNote(t *testing.T) {
	want := "(检测到重复的工具调用:最近 10 轮里同一调用重复 5 次,已停止本轮,可换个说法继续提问)"
	if got := loopDetectedNote(); got != want {
		t.Errorf("loop-detected note: got %q, want %q", got, want)
	}
}
