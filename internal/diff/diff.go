// Package diff 生成展示用行级 diff(权限模态与工具行展开共用)。
//
// 不是补丁格式:输出面向人眼扫读,保留少量上下文、跳过无关行;超大文件
// 退化为「N 行 → M 行」摘要,绝不让一次写入把界面撑爆。
package diff

import (
	"fmt"
	"strings"
)

const (
	// maxLines 参与逐行比较的行数上限;超过直接给摘要。
	maxLines = 4000
	// maxCells 限制参与 LCS 比较的 n*m 个单元(#97);DP 表另含边界行列,
	// 实际分配 (n+1)*(m+1) 格。
	maxCells = 4_000_000
	// maxOutput 输出行上限;超过截断并留一行 …
	maxOutput = 120
	// contextLines 每个变更块前后保留的上下文行数。
	contextLines = 3
)

// Text 返回 oldText → newText 的展示 diff。相同返回空串。
func Text(oldText, newText string) string {
	all, stats := rawOps(oldText, newText)
	if !stats.CountsKnown {
		return summary(countLines(oldText), countLines(newText))
	}

	var changes []int
	for i, o := range all {
		if o.kind != ' ' {
			changes = append(changes, i)
		}
	}
	if len(changes) == 0 {
		return ""
	}

	// 按块输出:相隔 ≤2*context 的变更并成一块,否则用 … 跳行。
	var out []string
	prevEnd := 0
	for p := 0; p < len(changes); {
		first := changes[p]
		last := first
		for p+1 < len(changes) && changes[p+1]-last <= contextLines*2 {
			p++
			last = changes[p]
		}
		start := first - contextLines
		if start < 0 {
			start = 0
		}
		if start > prevEnd {
			out = append(out, "…")
		} else if start < prevEnd {
			start = prevEnd
		}
		end := last + 1 + contextLines
		if end > len(all) {
			end = len(all)
		}
		for i := start; i < end; i++ {
			out = append(out, string(all[i].kind)+all[i].text)
		}
		prevEnd = end
		p++
	}
	if len(out) > maxOutput {
		out = append(out[:maxOutput], "…")
	}
	return strings.Join(out, "\n")
}

func summary(oldN, newN int) string {
	return fmt.Sprintf("(已修改：%d 行 → %d 行)", oldN, newN)
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1] // 末尾换行不是多出来的一空行
	}
	return lines
}

type op struct {
	kind byte // ' ' 上下文 / '-' 删除 / '+' 新增
	text string
}

// lcsOps 标准二维 LCS(格子数已在调用方限死),先删后增。
func lcsOps(a, b []string) (ops []op, added, removed int) {
	n, m := len(a), len(b)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			switch {
			case a[i-1] == b[j-1]:
				dp[i][j] = dp[i-1][j-1] + 1
			case dp[i-1][j] >= dp[i][j-1]:
				dp[i][j] = dp[i-1][j]
			default:
				dp[i][j] = dp[i][j-1]
			}
		}
	}
	var rev []op
	i, j := n, m
	for i > 0 && j > 0 {
		switch {
		case a[i-1] == b[j-1]:
			rev = append(rev, op{' ', a[i-1]})
			i--
			j--
		case dp[i-1][j] >= dp[i][j-1]:
			rev = append(rev, op{'-', a[i-1]})
			i--
		default:
			rev = append(rev, op{'+', b[j-1]})
			j--
		}
	}
	for ; i > 0; i-- {
		rev = append(rev, op{'-', a[i-1]})
	}
	for ; j > 0; j-- {
		rev = append(rev, op{'+', b[j-1]})
	}
	out := make([]op, len(rev))
	for k := range rev {
		out[len(rev)-1-k] = rev[k]
	}
	// #97:已匹配的行既没增也没删,从同一张 LCS 表取全量计数。
	matched := dp[n][m]
	return out, m - matched, n - matched
}
