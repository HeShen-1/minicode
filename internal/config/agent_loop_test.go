package config

import (
	"strings"
	"testing"
)

// 新增的 [agent] 循环配置口:默认值、显式设置与响亮失败的负向表驱动用例。
func TestLoadAgentLoopEnhancements(t *testing.T) {
	// 缺省值
	t.Run("defaults", func(t *testing.T) {
		t.Setenv("MINI_AGENT_DIR", t.TempDir())
		spec, err := LoadAgent()
		if err != nil {
			t.Fatalf("LoadAgent default: %v", err)
		}
		if !spec.ParallelTools || !spec.PromptCache || spec.MaxTokens != 0 || spec.SteerQueue {
			t.Fatalf("unexpected defaults: %+v", spec)
		}
	})

	// 显式合法值
	t.Run("explicit valid", func(t *testing.T) {
		writeToml(t, `
[agent]
parallel_tools = false
prompt_cache = false
max_tokens = 16384
steer_queue = true
`)
		spec, err := LoadAgent()
		if err != nil {
			t.Fatalf("LoadAgent valid: %v", err)
		}
		if spec.ParallelTools || spec.PromptCache || spec.MaxTokens != 16384 || !spec.SteerQueue {
			t.Fatalf("unexpected spec: %+v", spec)
		}
	})

	// 显式 0 表示沿用协议默认
	t.Run("max_tokens zero", func(t *testing.T) {
		writeToml(t, "[agent]\nmax_tokens = 0\n")
		spec, err := LoadAgent()
		if err != nil || spec.MaxTokens != 0 {
			t.Fatalf("max_tokens=0 should be valid: spec=%+v err=%v", spec, err)
		}
	})

	// 负向表驱动用例:负数、过小、类型错误/小数、未知字段全部点名报错
	negCases := []struct {
		name    string
		toml    string
		wantSub string
	}{
		{"negative max_tokens", "[agent]\nmax_tokens = -1\n", "agent.max_tokens"},
		{"too small max_tokens", "[agent]\nmax_tokens = 128\n", "agent.max_tokens"},
		{"float max_tokens", "[agent]\nmax_tokens = 1024.5\n", ""},
		{"string parallel_tools", "[agent]\nparallel_tools = \"yes\"\n", ""},
		{"int prompt_cache", "[agent]\nprompt_cache = 1\n", ""},
		{"string steer_queue", "[agent]\nsteer_queue = \"true\"\n", ""},
		{"unknown agent field", "[agent]\nunknown_loop_knob = true\n", "unknown_loop_knob"},
	}
	for _, tc := range negCases {
		t.Run(tc.name, func(t *testing.T) {
			writeToml(t, tc.toml)
			_, err := LoadAgent()
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if tc.wantSub != "" && !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error %q should mention %q", err.Error(), tc.wantSub)
			}
		})
	}
}
