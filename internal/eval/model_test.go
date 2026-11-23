package eval

import (
	"errors"
	"strings"
	"testing"
)

// glmCatalog 模拟 GLM 中转的清单(2026-11-23 实测形状):flash 只在 5.3 这一代,
// 另有 flashx 加速档;5.4 没有 flash。
var glmCatalog = []string{
	"glm-4.5", "glm-4.6", "glm-4.7", "glm-5", "glm-5.1", "glm-5.2",
	"glm-5.3", "glm-5.3-flash", "glm-5.3-flashx", "glm-5.3-flashx-legal", "glm-5.4",
}

func catalog(ids ...string) func() ([]string, error) {
	return func() ([]string, error) { return ids, nil }
}

func failed(err error) func() ([]string, error) {
	return func() ([]string, error) { return nil, err }
}

// 默认是主力 glm-5.4:改用同厂商版本最高的 flash;flashx 不算 flash 系列。
func TestPickEvalModelPrefersNewestVendorFlash(t *testing.T) {
	got := pickEvalModel("glm-5.4", "", catalog(glmCatalog...))
	if got.Model != "glm-5.3-flash" || !strings.Contains(got.Why, "glm-5.4") {
		t.Fatalf("got %+v", got)
	}
}

// 版本比较按数字段逐段比:5.10 比 5.9 新,不能按字符串比。
func TestPickEvalModelComparesVersionsNumerically(t *testing.T) {
	got := pickEvalModel("glm-6", "", catalog("glm-5.9-flash", "glm-5.10-flash", "glm-5.2-flash"))
	if got.Model != "glm-5.10-flash" {
		t.Fatalf("got %+v", got)
	}
}

// 厂商跟着默认模型走:DeepSeek 就用 DeepSeek 的 flash,不碰别家;
// 版本号写法不同(没有版本段)也能选上。
func TestPickEvalModelFollowsVendor(t *testing.T) {
	ids := append([]string{"deepseek-chat", "deepseek-flash"}, glmCatalog...)
	got := pickEvalModel("deepseek-v4", "", catalog(ids...))
	if got.Model != "deepseek-flash" || !strings.Contains(got.Why, "deepseek-v4") {
		t.Fatalf("got %+v", got)
	}
}

func TestPickEvalModelEchoCases(t *testing.T) {
	for _, tc := range []struct {
		name, def, override, want, why string
		fetch                          func() ([]string, error)
	}{
		{"显式指定优先", "glm-5.4", "glm-5.3-flashx", "glm-5.3-flashx", EvalModelEnv, catalog(glmCatalog...)},
		{"默认已是 flash", "glm-5.3-flash", "", "glm-5.3-flash", "已是 flash", failed(errors.New("must not fetch"))},
		{"清单拉不到则回落", "glm-5.4", "", "glm-5.4", "HTTP 404", failed(errors.New("模型清单 HTTP 404"))},
		{"没有同厂商 flash 则回落", "llama-3", "", "llama-3", "没有 llama", catalog(glmCatalog...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pickEvalModel(tc.def, tc.override, tc.fetch)
			if got.Model != tc.want || !strings.Contains(got.Why, tc.why) {
				t.Fatalf("got %+v, want model %q why contains %q", got, tc.want, tc.why)
			}
		})
	}
}
