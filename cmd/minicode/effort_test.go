package main

import (
	"strings"
	"testing"
)

// effort 档位是思考程度,不是 token 预算:说明行不得出现预算/tokens 字样。
func TestEffortDepthLabelIsNotBudget(t *testing.T) {
	for _, lvl := range []string{"off", "low", "medium", "high", "xhigh", "max"} {
		label := effortDepthLabel(lvl)
		if label == "" {
			t.Fatalf("%s 应有程度说明", lvl)
		}
		if strings.Contains(label, "预算") || strings.Contains(label, "token") {
			t.Fatalf("%s 说明不得谈预算: %q", lvl, label)
		}
	}
	if effortDepthLabel("custom") != "" {
		t.Fatal("未知档返回空,不猜")
	}
}

// 上下文窗口解析:显式配置优先,否则模型最大(GLM 1M),与 effort 无关。
func TestContextWindowResolution(t *testing.T) {
	if got := contextWindowFor("glm-5.3-flash", 0); got != 1_000_000 {
		t.Fatalf("GLM 默认应 1M, got %d", got)
	}
	if got := contextWindowFor("glm-5.3-flash", 4096); got != 4096 {
		t.Fatalf("显式配置优先, got %d", got)
	}
	if got := contextWindowFor("unknown", 0); got != 0 {
		t.Fatalf("未知模型不猜, got %d", got)
	}
}
