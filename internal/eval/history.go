// history.go — eval 结果历史序列(本机留档,test/ 整目录 gitignore)。
//
// 动机:`make eval` 只覆盖写 latest.json,两次运行之间没法区分「中转抽风的
// 波动」与「代码改坏的回归」——上一轮 25/25 用 134s、这一轮 201s,肉眼只能猜。
// 每次运行追加一行 JSONL,并与上一条对比:新失败 = 回归,上次失败这次过 = 修复,
// 只有时长变化 = 波动。对比结果直接打印在得分行之后。
package eval

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// historyEntry 一行历史:够复盘的最小信息。
type historyEntry struct {
	At         string   `json:"at"`
	Commit     string   `json:"commit"`
	Model      string   `json:"model"`
	Passed     int      `json:"passed"`
	Total      int      `json:"total"`
	DurationMS int64    `json:"duration_ms"`
	Failed     []string `json:"failed,omitempty"`
}

// appendHistory 追加一条并打印与上一条的差异。历史文件坏了不阻塞评测:
// 读不出就当没有历史,打印一行提示。
func appendHistory(out io.Writer, path string, cur historyEntry) {
	prev, err := readLastEntry(path)
	if err != nil {
		fmt.Fprintf(out, "eval 历史不可读(%v),当首次运行\n", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		line, _ := json.Marshal(cur)
		_, err = f.Write(append(line, '\n'))
		_ = f.Close()
	}
	if err != nil {
		fmt.Fprintf(out, "eval 历史写入失败: %v\n", err)
		return
	}
	if prev == nil {
		fmt.Fprintf(out, "eval 历史: 首次记录,已写入 test/results/history.jsonl\n")
		return
	}
	printDiff(out, *prev, cur)
}

// readLastEntry 读最后一行(倒着扫,文件小直接全读)。
func readLastEntry(path string) (*historyEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		var e historyEntry
		if err := json.Unmarshal([]byte(lines[i]), &e); err != nil {
			return nil, fmt.Errorf("末行解析: %w", err)
		}
		return &e, nil
	}
	return nil, fmt.Errorf("历史为空")
}

// printDiff 与上一条对比:回归(新失败)/ 修复(不再失败)/ 波动(时长变化)。
func printDiff(out io.Writer, prev, cur historyEntry) {
	fmt.Fprintf(out, "eval 历史: 上次 %d/%d @%s %s → 本次 %d/%d @%s %s\n",
		prev.Passed, prev.Total, prev.Commit, prev.Model, cur.Passed, cur.Total, cur.Commit, cur.Model)
	prevFail, curFail := toSet(prev.Failed), toSet(cur.Failed)
	var regressed, fixed []string
	for n := range curFail {
		if !prevFail[n] {
			regressed = append(regressed, n)
		}
	}
	for n := range prevFail {
		if !curFail[n] {
			fixed = append(fixed, n)
		}
	}
	sortStrings(regressed)
	sortStrings(fixed)
	if len(regressed) > 0 {
		fmt.Fprintf(out, "  ⚠ 回归(上次过、本次挂): %s\n", strings.Join(regressed, ", "))
	}
	if len(fixed) > 0 {
		fmt.Fprintf(out, "  ✓ 修复(上次挂、本次过): %s\n", strings.Join(fixed, ", "))
	}
	if prev.Model != cur.Model {
		fmt.Fprintf(out, "  · 模型不同(%s → %s),分数不可直接比\n", prev.Model, cur.Model)
	}
	ratio := ratio64(cur.DurationMS, prev.DurationMS)
	switch {
	case ratio >= 1.5:
		fmt.Fprintf(out, "  · 总时长 %ds → %ds(×%.1f,慢;若通过数不变多半是中转波动)\n", prev.DurationMS/1000, cur.DurationMS/1000, ratio)
	case ratio <= 0.67:
		fmt.Fprintf(out, "  · 总时长 %ds → %ds(×%.1f,快)\n", prev.DurationMS/1000, cur.DurationMS/1000, ratio)
	}
}

func toSet(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

func sortStrings(xs []string) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

func ratio64(a, b int64) float64 {
	if b == 0 {
		return 1
	}
	return float64(a) / float64(b)
}

// failedNames 失败场景名(排序后)。
func failedNames(results []record) []string {
	var out []string
	for _, r := range results {
		if !r.Pass {
			out = append(out, r.Name)
		}
	}
	sortStrings(out)
	return out
}

// gitShortHash 当前提交短 hash;不在 git 里或没装 git 返回 "?"。
func gitShortHash(root string) string {
	cmd := exec.Command("git", "-C", root, "rev-parse", "--short", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(out))
}
