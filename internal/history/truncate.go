// truncate.go — 工具输出封顶。
package history

import (
	"fmt"
	"strings"
	"sync/atomic"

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

// Truncate 上下文截断:工具输出封顶,砍尾并标注。
// 没有这层,一次读大文件就能把消息历史撑爆——注意力被塞满无关内容,
// 表现就是越聊越笨,而且每轮请求都在为这些 token 付费。
func Truncate(text string) string {
	limitLines, limitChars := Limits()
	lines := strings.Split(text, "\n")
	if len(lines) <= limitLines && len(text) <= limitChars {
		return text
	}
	kept := strings.Join(lines[:min(len(lines), limitLines)], "\n")
	if len(kept) > limitChars {
		kept = textcut.Cut(kept, limitChars)
	}
	return fmt.Sprintf("%s\n\n[... 已截断:原本共 %d 行 ...]", kept, len(lines))
}
