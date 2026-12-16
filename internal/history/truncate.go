// truncate.go — 工具输出封顶。
package history

import (
	"fmt"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/textcut"
)

// limits 是 Truncate 的运行期上限,默认 config.MaxToolLines / MaxToolChars。
// [agent].tool_output_max_* 经 SetLimits 注入;用 atomic 避免 Truncate 热路径加锁。
var (
	maxLines atomic.Int64
	maxChars atomic.Int64
)

func init() {
	maxLines.Store(config.MaxToolLines)
	maxChars.Store(config.MaxToolChars)
}

// SetLimits 更新封顶(启动期调一次;非法值退回默认,调用方已在上层点名报错)。
func SetLimits(lines, chars int) {
	if lines > 0 {
		maxLines.Store(int64(lines))
	}
	if chars > 0 {
		maxChars.Store(int64(chars))
	}
}

// Limits 返回当前生效的上限(read_file 据此推导每页行数)。
func Limits() (lines, chars int) {
	return int(maxLines.Load()), int(maxChars.Load())
}

// Truncate 上下文截断:工具输出封顶,保留头尾并省略中间。
// 相比纯砍尾,头+尾保留(60% 头 / 40% 尾)能同时保住命令头部上下文与末尾
// 编译/测试失败堆栈,避免把最关键的报错行截掉。
func Truncate(text string) string {
	limitLines, limitChars := Limits()
	lines := strings.Split(text, "\n")
	if len(lines) <= limitLines && len(text) <= limitChars {
		return text
	}
	if len(lines) > limitLines {
		trailingNL := strings.HasSuffix(text, "\n")
		work := lines
		if trailingNL {
			work = lines[:len(lines)-1]
		}
		if len(work) > limitLines {
			headN := limitLines * 60 / 100
			if headN < 1 {
				headN = 1
			}
			tailN := limitLines - headN
			omitted := len(work) - headN - tailN
			head := strings.Join(work[:headN], "\n")
			tail := ""
			if tailN > 0 {
				tail = strings.Join(work[len(work)-tailN:], "\n")
			}
			headBudget := limitChars * 60 / 100
			tailBudget := limitChars - headBudget
			if len(head) > headBudget {
				head = textcut.Cut(head, headBudget)
			}
			if len(tail) > tailBudget {
				tail = cutTail(tail, tailBudget)
			}
			suffix := ""
			if trailingNL {
				suffix = "\n"
			}
			if tail == "" {
				return fmt.Sprintf("%s\n[... 已截断:原本共 %d 行,省略 %d 行 ...]%s", head, len(work), omitted, suffix)
			}
			return fmt.Sprintf("%s\n[... 已截断:原本共 %d 行,省略中间 %d 行 ...]\n%s%s", head, len(work), omitted, tail, suffix)
		}
	}
	// 行数未超但字节数超限(如长 JSON 行或超宽日志):同样按字节留头+留尾。
	headBudget := limitChars * 60 / 100
	tailBudget := limitChars - headBudget
	head := textcut.Cut(text, headBudget)
	tail := cutTail(text, tailBudget)
	return fmt.Sprintf("%s\n[... 已截断:原本共 %d 行,%d 字节 ...]\n%s", head, len(lines), len(text), tail)
}

// cutTail 从字符串尾部截取至多 maxBytes 字节,落在合法 UTF-8 符文边界上。
func cutTail(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	// 若落入多字节 UTF-8 续字节(10xxxxxx),向前移至下一个完整符文起点。
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
