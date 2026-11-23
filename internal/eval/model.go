// model.go — 评测用模型的选择。评测不跑主力模型:主力档高峰期频繁 529(中转
// 过载),一次失败就毁一个场景;同厂商的 flash 系列稳定、便宜,而回归测的是
// harness 行为,不依赖旗舰模型。型号不写死——启动时拉后端的模型清单现挑,
// 换厂商(DeepSeek)或出新 flash 都自然跟随。
package eval

import (
	"fmt"
	"strconv"
	"strings"
)

// EvalModelEnv 显式指定评测模型的环境变量(逃生舱):非空则原样使用,不再推导。
const EvalModelEnv = "MINI_EVAL_MODEL"

// EvalRetries 评测的重试上限(#63):无人值守,多等一会儿没有代价,主力模型
// 高峰期的 529 靠它扛过去。仍受每个场景 3 分钟超时的约束。
const EvalRetries = 20

// flashSuffix flash 系列的判定:以它结尾。flashx 这类加速档是另一档,不算。
const flashSuffix = "-flash"

// evalChoice 评测用的模型与来历(打印给用户:选了什么、为什么)。
type evalChoice struct {
	Model string
	Why   string
}

// pickEvalModel 纯函数,清单拉取由调用方注入(测试不打网络):
//   - override 非空:原样使用;
//   - 默认模型已是 flash 系列:原样使用;
//   - 否则在清单里挑同厂商、以 -flash 结尾、版本最高的型号;
//   - 清单拉不到或没有匹配:回落默认模型,Why 写明原因,不静默吞。
func pickEvalModel(def, override string, fetch func() ([]string, error)) evalChoice {
	def, override = strings.TrimSpace(def), strings.TrimSpace(override)
	if override != "" {
		return evalChoice{override, EvalModelEnv + " 指定"}
	}
	if isFlash(def) {
		return evalChoice{def, "默认模型已是 flash 系列"}
	}
	ids, err := fetch()
	if err != nil {
		return evalChoice{def, fmt.Sprintf("模型清单拉取失败,沿用默认模型(%v)", err)}
	}
	best, bestVer := "", []int(nil)
	for _, id := range ids {
		if vendorOf(id) != vendorOf(def) || !isFlash(id) {
			continue
		}
		if v := versionOf(id); best == "" || newer(v, bestVer) {
			best, bestVer = id, v
		}
	}
	if best == "" {
		return evalChoice{def, fmt.Sprintf("清单里没有 %s 的 flash 系列,沿用默认模型", vendorOf(def))}
	}
	return evalChoice{best, "默认模型 " + def + " 的 flash 系列"}
}

func isFlash(id string) bool {
	return strings.HasSuffix(strings.ToLower(id), flashSuffix)
}

// vendorOf 型号里首个分隔符之前的厂商前缀(glm-5.4 → glm;deepseek-v4 → deepseek)。
func vendorOf(id string) string {
	if i := strings.IndexAny(id, "-_"); i >= 0 {
		return strings.ToLower(id[:i])
	}
	return strings.ToLower(id)
}

// versionOf 厂商前缀与 -flash 之间的版本号(glm-5.3-flash → [5 3]);
// 含非数字段时返回 nil,视为无版本。
func versionOf(id string) []int {
	mid := strings.TrimSuffix(strings.TrimPrefix(id, vendorOf(id)+"-"), flashSuffix)
	var out []int
	for _, seg := range strings.Split(mid, ".") {
		n, err := strconv.Atoi(seg)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}

// newer a 是否比 b 新:逐段比较,前缀相同则段数多者新;无版本(nil)最旧。
func newer(a, b []int) bool {
	for i := range a {
		if i >= len(b) || a[i] > b[i] {
			return true
		}
		if a[i] < b[i] {
			return false
		}
	}
	return false
}
