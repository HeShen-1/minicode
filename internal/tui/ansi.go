// Package tui 是界面组件层的根包(#82 / ADR-0001):放所有组件共用的内核——
// 这里是共享的 ANSI 文本助手(剥转义序列、按显示宽截断纯文本与带 SGR 两式
// 及其 OSC 助手),以及 OSC 8 链接助手(LinkifyPaths / LinkInput,#88):路径
// 链接化是工具卡与历史 / 管道路径共用的内核,不专属哪个组件,所以也住在
// 根包。组件本身各住一个子包(如 statusbar);组件约定见
// docs/adr/0001-tui-components-are-pure-functions.md。纯搬自 cmd/minicode
// (#83、#88),行为逐字节不变,所有调用方共用这一份实现。
package tui

import (
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// Strip 剥掉 SGR 等 CSI 与 OSC 序列(含 OSC 8 超链接包裹),取纯文本
// (宽度计算用)。OSC 必须一并剥:#46 之后工具行普遍带链接包裹,一是宽度
// 计算会把 URL 字节当可见宽度,二是查看器 / [ 灌回 scrollback 时会把裸
// ESC]8;;… 泄给终端(评审 P1)。OSC 8 的可见文本在两段包裹之间,保留。
func Strip(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				i = j + 1
				continue
			}
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == ']' {
			// OSC 以 BEL 或 ST(ESC \) 结界;找不到终界则整段丢弃,
			// 不把半截序列当正文漏出去。
			j, done := i+2, false
			for ; j < len(s); j++ {
				if s[j] == 0x07 {
					i, done = j+1, true
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					i, done = j+2, true
					break
				}
			}
			if done {
				continue
			}
			return b.String()
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// oscEnd 返回从 i 起(s[i] == ESC, s[i+1] == ']')的 OSC 序列结束后的下标:
// 终界是 BEL 或 ST(ESC\),与 Strip 同一套界。没有终界返回 -1。
func oscEnd(s string, i int) int {
	for j := i + 2; j < len(s); j++ {
		if s[j] == 0x07 {
			return j + 1
		}
		if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
			return j + 2
		}
	}
	return -1
}

// OSC8Track 用一段 OSC 序列更新「当前未闭合的 OSC 8 开链序列」:开链返回它
// 本身(供下一行重放),闭链清空;其它 OSC(标题等)不动状态。
func OSC8Track(cur, seq string) string {
	if !strings.HasPrefix(seq, "\x1b]8;") {
		return cur
	}
	body := strings.TrimSuffix(strings.TrimSuffix(seq[4:], "\x1b\\"), "\a")
	if i := strings.IndexByte(body, ';'); i >= 0 && body[i+1:] != "" {
		return seq
	}
	return ""
}

// FitHead 按显示宽从头部保留并加 …(纯文本路径,只在单段仍超宽的退化场景)。
func FitHead(s string, w int) string {
	if w < 1 {
		return ""
	}
	if uniseg.StringWidth(s) <= w {
		return s
	}
	rs := []rune(s)
	acc := 0
	for i, r := range rs {
		rw := uniseg.StringWidth(string(r))
		if acc+rw > w-1 {
			return string(rs[:i]) + "…"
		}
		acc += rw
	}
	return s
}

// FitHeadANSI 按可见宽度截断带 SGR 的行:转义序列原样保留、不占宽度,
// 截断处补 … 并复位样式(否则残色会泄到下一行/滚动区)。
// transcript 的实时更新与回看重画都走这里——旧 FitHead 会把转义字节
// 当可见字符,既提前截断又可能劈开序列。
func FitHeadANSI(s string, w int) string {
	if w < 1 {
		return ""
	}
	if uniseg.StringWidth(Strip(s)) <= w {
		return s
	}
	var b strings.Builder
	acc := 0
	cut := false
	link := "" // 截断点处未闭合的 OSC 8 开链序列(#69:查看器行带链接)
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				b.WriteString(s[i : j+1])
				i = j + 1
				continue
			}
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == ']' {
			// OSC(工具行的 OSC 8 链接)整段保留、不占宽度;没有终界就此停笔,不把
			// 半截序列写出去(同 Strip)。#69:查看器行带链接后,截断点落进 OSC
			// 会留下一段未结的 OSC,终端把它后面的整帧都当成 OSC 参数吞掉。
			e := oscEnd(s, i)
			if e < 0 {
				cut = true
				break
			}
			b.WriteString(s[i:e])
			link = OSC8Track(link, s[i:e])
			i = e
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := uniseg.StringWidth(string(r))
		if acc+rw > w-1 {
			cut = true
			break
		}
		b.WriteString(s[i : i+size])
		acc += rw
		i += size
	}
	if cut {
		if link != "" {
			b.WriteString("\x1b]8;;\x1b\\") // 截在链接里:先闭链,省略号与其后的帧不再是链接
		}
		b.WriteString("…\x1b[0m")
	}
	return b.String()
}
