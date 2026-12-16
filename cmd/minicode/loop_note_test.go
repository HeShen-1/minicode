package main

import (
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
)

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
	if turnCompactorFor(false, nil, 100000) != nil {
		t.Error("disabled turn compaction must yield a nil compactor")
	}
	if turnCompactorFor(true, nil, 100000) == nil {
		t.Error("enabled turn compaction must yield a compactor")
	}
}

func TestMergeAgentOptsAndNotes(t *testing.T) {
	if truncatedNote() == "" {
		t.Fatal("truncatedNote must be non-empty")
	}
	// 默认配置不污染 nil opts
	def := config.AgentSpec{PromptCache: true, MaxTokens: 0}
	if got := mergeAgentOpts(nil, def); got != nil {
		t.Fatalf("default config should keep nil opts, got %v", got)
	}
	// 显式关闭 prompt_cache 与指定 max_tokens,不破坏原有 thinking opts
	base := map[string]any{"thinking": true, "thinking_budget": 2048}
	got := mergeAgentOpts(base, config.AgentSpec{PromptCache: false, MaxTokens: 16384})
	if got["thinking"] != true || got["prompt_cache"] != false || got["max_tokens"] != 16384 {
		t.Fatalf("merged opts mismatch: %v", got)
	}
	if _, mutated := base["max_tokens"]; mutated {
		t.Fatal("mergeAgentOpts must not mutate base map")
	}
	// 非 TTY 时 steeringSourceFor 恒为 nil
	if steeringSourceFor(true, nil) != nil {
		t.Fatal("nil lineSource must yield nil steering source")
	}
}
