// Package textcut:按字节上限截断字符串,但绝不切断 UTF-8 多字节字符。
// 截断点落在汉字等 3 字节字符中间会产出裸 \xe8 类无效字节——这些字节既污染
// 终端回显,也会作为无效 UTF-8 进入模型上下文。全仓库所有"按长度截断文本"
// 的位置都应走这里(2026-11-17 验收发现,review-followup)。
package textcut

import "unicode/utf8"

// Cut 返回 s 的前至多 max 字节,截断点回退到最近的 rune 边界。
// max >= len(s) 时原样返回;max <= 0 返回空串。
func Cut(s string, max int) string {
	if max >= len(s) {
		return s
	}
	if max <= 0 {
		return ""
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
