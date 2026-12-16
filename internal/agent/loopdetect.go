// loopdetect.go — 重复工具调用检测(#61)。主循环缺省不限轮之后,原 20 轮硬上限
// 「防模型无限循环调工具」的保护意图没有承接者,只剩用户打断。做法学 crush
// (charmbracelet/crush internal/agent/loop_detection.go):滑动窗口内同一
// 「工具名 + 入参 + 输出」签名重复出现即判死循环。它针对死循环本身,不误伤
// 几十轮的正常长任务。
package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/HeShen-1/minicode/internal/llm"
)

// 窗口与阈值是导出常量:没有需求之前不开配置口(配置即产品 ≠ 每个数都是
// 旋钮),但 REPL 提示行要点名具体数字,直接引用而非在 cmd 里复制一份。
const (
	// LoopWindow 参与计数的最近轮数(crush:10)。
	LoopWindow = 10
	// LoopThreshold 窗口内同一签名出现次数达到它即停止(crush:超过 5 次)。
	LoopThreshold = 5
	// loopNudgeThreshold 同一签名达到该次数时先注入一次软反思提示,给模型换思路的机会。
	loopNudgeThreshold = 3
	// errStreakNudgeThreshold 连续全部工具均失败的轮数达到该值时注入软反思提示。
	errStreakNudgeThreshold = 4
	// loopSoftNudge 注入给模型的反思提示文案(附在 user 消息末尾,不打断对话)。
	loopSoftNudge = "[系统提示: 最近多轮工具调用重复或持续失败，请停下来重新审视根因并更换思路，不要重复相同尝试。]"
)

// loopDetector 单个 Run 内的滑动窗口。签名 = 一轮内全部工具调用的
// (名, 入参, 结果) 合并;没有工具调用的轮次不参与。
type loopDetector struct {
	enabled   bool
	window    []string // 最近 LoopWindow 轮的签名(哈希),按时间序
	counts    map[string]int
	errStreak int  // 连续全部工具调用均返回 isErr=true 的轮数
	nudged    bool // 本问是否已发过软反思提示(至多一次,避免刷屏)
}

func newLoopDetector(enabled bool) *loopDetector {
	return &loopDetector{enabled: enabled, counts: map[string]int{}}
}

// observe 记录一轮工具调用,窗口内同一签名达到 LoopThreshold 次即返回 true。
// 没有工具调用的轮次不参与。len(outputs) 必须等于 len(calls)(与 tool_result 一一对应)。
func (d *loopDetector) observe(calls []llm.ToolCall, outputs []string) bool {
	stop, _ := d.observeDetailed(calls, outputs, false)
	return stop
}

// observeDetailed 记录一轮工具调用(含本轮是否全失败),返回:
//   - hardStop: 同一签名达到 LoopThreshold,判定死循环硬停机
//   - softNudge: 达到提前反思阈值(重复 3 次或连续 4 轮全错)时返回一次性反思提示
func (d *loopDetector) observeDetailed(calls []llm.ToolCall, outputs []string, allErr bool) (hardStop bool, softNudge string) {
	if !d.enabled || len(calls) == 0 {
		return false, ""
	}
	if allErr {
		d.errStreak++
	} else {
		d.errStreak = 0
	}
	count := d.pushCount(turnSignature(calls, outputs))
	if count >= LoopThreshold {
		return true, ""
	}
	if !d.nudged && (count >= loopNudgeThreshold || d.errStreak >= errStreakNudgeThreshold) {
		d.nudged = true
		return false, loopSoftNudge
	}
	return false, ""
}

// turnSignature 一轮的签名:全部工具调用的「名 + 入参 + 输出」依序合并。
// 入参走 json.Marshal 而非 %v:Go map 打印按键排序,但 any 里的数字会被
// 格式化成带 exponents 的形式,同一份入参在不同轮可能打印不同——json 对
// map 同样按键排序,且与模型送来的 JSON 文本同构,是更稳的等价口径。
func turnSignature(calls []llm.ToolCall, outputs []string) string {
	h := sha256.New()
	for i, c := range calls {
		input, _ := json.Marshal(c.Input)
		h.Write([]byte(c.Name))
		h.Write([]byte{0})
		h.Write(input)
		h.Write([]byte{0})
		h.Write([]byte(outputs[i]))
		h.Write([]byte{1})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// push 压入窗口:满了先弹最老的一份,再计数;返回是否达到阈值。
func (d *loopDetector) push(sig string) bool {
	return d.pushCount(sig) >= LoopThreshold
}

// pushCount 压入窗口并返回 sig 当前在窗口内的出现次数。
func (d *loopDetector) pushCount(sig string) int {
	if len(d.window) >= LoopWindow {
		old := d.window[0]
		d.window = d.window[1:]
		if n := d.counts[old]; n <= 1 {
			delete(d.counts, old)
		} else {
			d.counts[old] = n - 1
		}
	}
	d.window = append(d.window, sig)
	d.counts[sig]++
	return d.counts[sig]
}
