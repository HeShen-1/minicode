package main

import "testing"

// #61:提示行点名窗口与阈值,数字直接取 agent 包常量——两处不漂移。
func TestLoopDetectedNote(t *testing.T) {
	want := "(检测到重复的工具调用:最近 10 轮里同一调用重复 5 次,已停止本轮,可换个说法继续提问)"
	if got := loopDetectedNote(); got != want {
		t.Errorf("loop-detected note: got %q, want %q", got, want)
	}
}

// #62:提示行点名保留回合数;关闭开关时压缩器为 nil(loop 不压缩)。
func TestTurnCompactedNoteAndToggle(t *testing.T) {
	want := "(本轮中途历史已压缩为摘要,保留了最近 2 回合的完整工具调用,可继续提问)"
	if got := turnCompactedNote(); got != want {
		t.Errorf("turn-compacted note: got %q, want %q", got, want)
	}
	if turnCompactorFor(false, nil) != nil {
		t.Error("disabled turn compaction must yield a nil compactor")
	}
	if turnCompactorFor(true, nil) == nil {
		t.Error("enabled turn compaction must yield a compactor")
	}
}
