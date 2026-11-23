// toolout.go — [agent] 段里工具输出封顶的两个口。
//
// 动机:history.Truncate 的 50 行 / 4000 字符是硬编码常量,read_file 的 45 行
// 也是由它推导的——读一个 500 行的 Go 文件要翻 11 页,每页还要带一行指引。
// 这两个数显然是「个人偏好」,按「配置即产品」进 .minicode.toml;默认值不变,
// 管道/评测输出逐字节不动。
package config

import "fmt"

const (
	// DefaultToolOutputMaxLines 单个工具输出最多保留的行数(历史硬编码)。
	DefaultToolOutputMaxLines = 50
	// DefaultToolOutputMaxChars 单个工具输出最多保留的字符数(历史硬编码)。
	DefaultToolOutputMaxChars = 4000
	// MinToolOutputMaxLines 下限:再小连 read_file 的一页指引都放不下。
	MinToolOutputMaxLines = 20
	// MinToolOutputMaxChars 下限:一行 80 列中文 UTF-8 约 240 字节,至少容几行。
	MinToolOutputMaxChars = 1000
)

// decodeToolOutput 解析 tool_output_max_lines / tool_output_max_chars。
// 任何一项非法都点名报错(配置即产品:绝不静默吞)。
func decodeToolOutput(maxLines, maxChars *int) (int, int, error) {
	lines, chars := DefaultToolOutputMaxLines, DefaultToolOutputMaxChars
	if maxLines != nil {
		if *maxLines < MinToolOutputMaxLines {
			return 0, 0, fmt.Errorf("agent.tool_output_max_lines 不能小于 %d( got %d)", MinToolOutputMaxLines, *maxLines)
		}
		lines = *maxLines
	}
	if maxChars != nil {
		if *maxChars < MinToolOutputMaxChars {
			return 0, 0, fmt.Errorf("agent.tool_output_max_chars 不能小于 %d( got %d)", MinToolOutputMaxChars, *maxChars)
		}
		chars = *maxChars
	}
	return lines, chars, nil
}
