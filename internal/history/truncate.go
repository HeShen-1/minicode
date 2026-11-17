// Package history 是模型的"工作记忆"管理层(Python 版的 context.py,
// 改名避让标准库 context)。compaction(阶段 2 的 Go 移植)以后也长在这里。
package history

import (
	"fmt"
	"strings"

	"github.com/HeShen-1/mini-agent/internal/config"
	"github.com/HeShen-1/mini-agent/internal/textcut"
)

// Truncate 上下文截断:工具输出封顶,砍尾并标注。
// 没有这层,一次读大文件就能把消息历史撑爆——注意力被塞满无关内容,
// 表现就是越聊越笨,而且每轮请求都在为这些 token 付费。
func Truncate(text string) string {
	lines := strings.Split(text, "\n")
	if len(lines) <= config.MaxToolLines && len(text) <= config.MaxToolChars {
		return text
	}
	kept := strings.Join(lines[:config.MaxToolLines], "\n")
	if len(kept) > config.MaxToolChars {
		kept = textcut.Cut(kept, config.MaxToolChars)
	}
	return fmt.Sprintf("%s\n\n[... 已截断:原本共 %d 行 ...]", kept, len(lines))
}
