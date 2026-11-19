// history.go — 提示历史(v3 输入编辑器):↑↓ 翻历史,Ctrl-R 反向搜索。
//
// 持久化在 ~/.minicode/history.jsonl:一条 JSON 字符串一行,多行提示原样保存。
// 历史是便利设施不是会话数据:读写失败静默降级(不阻塞 REPL),上限 200 条。
package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const historyLimit = 200

type promptHistory struct {
	entries []string
	path    string
}

func newPromptHistory() *promptHistory {
	return &promptHistory{path: historyPath()}
}

// historyPath 与 sessions 同根:~/.minicode/history.jsonl。取不到 home 时
// 返回空串,所有方法退化为纯内存(仍然可用,只是不持久化)。
func historyPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".minicode", "history.jsonl")
}

// load 读历史文件;坏行跳过(历史不是真理来源,不值得为一行坏 JSON 罢工)。
func (h *promptHistory) load() {
	if h == nil || h.path == "" {
		return
	}
	f, err := os.Open(h.path)
	if err != nil {
		return
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var s string
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil || s == "" {
			continue
		}
		lines = append(lines, s)
	}
	if len(lines) > historyLimit {
		lines = lines[len(lines)-historyLimit:]
	}
	h.entries = lines
}

// add 追加一条历史;空/与上一条相同跳过,超上限掐头。写盘失败静默。
func (h *promptHistory) add(s string) {
	if h == nil || s == "" {
		return
	}
	if rs := []rune(s); len(rs) > 4096 {
		s = string(rs[:4096])
	}
	if n := len(h.entries); n > 0 && h.entries[n-1] == s {
		return
	}
	h.entries = append(h.entries, s)
	if len(h.entries) > historyLimit {
		h.entries = h.entries[len(h.entries)-historyLimit:]
	}
	h.save()
}

func (h *promptHistory) save() {
	if h == nil || h.path == "" {
		return
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	for _, s := range h.entries {
		if err := enc.Encode(s); err != nil {
			return
		}
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o755); err != nil {
		return
	}
	_ = os.WriteFile(h.path, []byte(b.String()), 0o600)
}

func (h *promptHistory) len() int { return len(h.entries) }

func (h *promptHistory) at(i int) string {
	if i < 0 || i >= len(h.entries) {
		return ""
	}
	return h.entries[i]
}

// find 从 from(不含)向前找大小写不敏感的子串匹配,返回条目与下标。
func (h *promptHistory) find(query string, from int) (string, int, bool) {
	if query == "" {
		return "", 0, false
	}
	q := strings.ToLower(query)
	if from > len(h.entries) {
		from = len(h.entries)
	}
	for i := from - 1; i >= 0; i-- {
		if strings.Contains(strings.ToLower(h.entries[i]), q) {
			return h.entries[i], i, true
		}
	}
	return "", 0, false
}
