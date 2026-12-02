// Package diffrender 将结构化差异行渲染为终端行(#97,ADR-0001)。
package diffrender

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/syntax"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// Options 显式给出本次渲染的主题、语言和排版约束(#97)。
type Options struct {
	Theme            theme.Theme
	Lang             string
	WithNo           bool
	Width            int  // 正数启用自适应行号栏和尾截;零值保留既有排版(#97)。
	LegacyToolDetail bool // #97:保留工具卡明细的词法样式字节。
}

// Render 统一渲染原文比较和文本回退解析得到的差异行。
func Render(lines []diff.Line, opts Options) []string {
	if len(lines) == 0 {
		return nil
	}
	noWidth := numberWidth(lines, opts)
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, renderLine(line, opts, noWidth))
	}
	return out
}

func numberWidth(lines []diff.Line, opts Options) int {
	switch {
	case !opts.WithNo || opts.Theme.Name == "plain":
		return 0
	case opts.Width <= 0:
		return 5 // #97:保留现有全屏查看器的栏宽。
	case opts.Width < 60:
		return 0
	}
	width := 1
	for _, line := range lines {
		width = max(width, len(lineNo(line.OldNo)), len(lineNo(line.NewNo)))
	}
	return width
}

func renderLine(line diff.Line, opts Options, noWidth int) string {
	th := opts.Theme
	body, shortened := safePrefix(line.Text, opts.Width)
	if line.Kind == '~' || line.Kind == '@' {
		return fitRow(body, shortened, opts.Width, opts.Width, func(end int, clipped bool) string {
			fitted := body[:end]
			if clipped {
				fitted += "…"
			}
			if line.Kind == '@' && th.Name != "plain" {
				return foreground(th.DiffHunk, fitted)
			}
			return fitted
		})
	}
	prefix, color := " ", th.DiffContext
	switch line.Kind {
	case '+':
		prefix, color = "+", th.DiffAdd
	case '-':
		prefix, color = "-", th.DiffDel
	}
	if th.Name == "plain" {
		color = "" // #98:即使 TOML 覆盖了 plain 的令牌,差异仍维持无色前缀。
	}
	var gutter string
	if noWidth > 0 {
		gutter = fmt.Sprintf("%*s %*s │ ", noWidth, lineNo(line.OldNo), noWidth, lineNo(line.NewNo))
	}
	gutterWidth := tui.TerminalWidth(gutter)
	if opts.Width > 0 && gutterWidth >= opts.Width {
		gutter, gutterWidth = "", 0
	}
	if gutter != "" {
		gutter = foreground(th.DiffLineno, gutter)
	}
	if opts.Width <= 0 {
		return gutter + renderBody(opts, color, prefix, body)
	}
	// #98:先给词法器含词边界的安全前缀,再按物理列裁剪。
	var tokens []syntax.Token
	if th.Name != "plain" && opts.Lang != "" && (th.SyntaxKeyword != "" || th.SyntaxString != "" || th.SyntaxComment != "") {
		tokens = syntax.Tokens(body, opts.Lang)
	}
	return fitRow(body, shortened, opts.Width, opts.Width-gutterWidth-1, func(end int, clipped bool) string {
		return gutter + paintBody(opts, color, prefix, body, tokens, end, clipped)
	})
}

// fitRow 以着色后的宽度为准。SGR 可能分开 Unicode 簇,改变实际计宽(#97)。
func fitRow(body string, shortened bool, width, bodyWidth int, format func(int, bool) string) string {
	if width <= 0 {
		return format(len(body), false)
	}
	for ; bodyWidth >= 0; bodyWidth-- {
		row := format(fitBody(body, bodyWidth, shortened))
		if tui.TerminalWidth(row) <= width {
			return row
		}
	}
	return "…"
}

// safePrefix 限制净化与词法器的输入,并为截断边缘的标识符多读最多 64 字节(#98)。
func safePrefix(body string, width int) (string, bool) {
	if width <= 0 || width > len(body)/32 || len(body) <= 512 {
		return safeText(body, width > 0), false
	}
	end := max(512, width*32)
	for lower := end - (utf8.UTFMax - 1); end > lower && end < len(body) && !utf8.RuneStart(body[end]); {
		end--
	}
	limit := min(len(body), end+64)
	for end < limit {
		r, size := utf8.DecodeRuneInString(body[end:])
		if end+size > limit || (r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r)) {
			break
		}
		end += size
	}
	return safeText(body[:end], true), end < len(body)
}

// safeText 阻断原文件控制序列(#97)。无宽度预算时保留旧版 TAB 表现。
func safeText(body string, expandTabs bool) string {
	if expandTabs {
		body = strings.ReplaceAll(body, "\t", "    ")
	}
	body = strings.ReplaceAll(body, "\x1b", "^[")
	return strings.Map(func(r rune) rune {
		if (r != '\t' && unicode.IsControl(r)) ||
			(expandTabs && r != '\u200d' && unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, body)
}

// fitBody 只走到预算边缘,避免每轮精确校验都扫完整的超长行(#98)。
// 空宽字符也受字节预算约束,否则一个组合簇就可能占满整个快照。
func fitBody(body string, width int, shortened bool) (int, bool) {
	if width <= 0 {
		return 0, false
	}
	byteBudget := len(body)
	if width <= len(body)/32 {
		byteBudget = max(256, width*32)
	}
	end, ellipsisAt, cells, state := 0, 0, 0, -1
	for rest := body; rest != ""; {
		var cluster string
		cluster, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		// #98:有界前缀的末簇可能延伸到未扫描的区域,不能把半簇画上屏。
		if shortened && rest == "" {
			return ellipsisAt, true
		}
		cells += tui.TerminalWidth(cluster)
		if cells > width || end+len(cluster) > byteBudget {
			return ellipsisAt, true
		}
		end += len(cluster)
		if cells < width {
			ellipsisAt = end
		}
	}
	return end, shortened
}

func renderBody(opts Options, diffColor, prefix, body string) string {
	th, lang := opts.Theme, opts.Lang
	if th.Name == "plain" {
		return prefix + body
	}
	if opts.LegacyToolDetail {
		return foreground(diffColor, prefix+th.HighlightSyntax(body, lang))
	}
	if lang == "" || (th.SyntaxKeyword == "" && th.SyntaxString == "" && th.SyntaxComment == "") {
		return foreground(diffColor, prefix+body)
	}
	return paintBody(opts, diffColor, prefix, body, syntax.Tokens(body, lang), len(body), false)
}

func paintBody(opts Options, diffColor, prefix, body string, tokens []syntax.Token, end int, clipped bool) string {
	ellipsis := ""
	if clipped {
		ellipsis = "…"
	}
	if len(tokens) == 0 || (len(tokens) == 1 && tokens[0].Kind == "plain") {
		return foreground(diffColor, prefix+body[:end]+ellipsis)
	}
	// #97:词法段会复位前景,普通段必须显式恢复差异色。
	th := opts.Theme
	var out strings.Builder
	if opts.LegacyToolDetail {
		out.WriteString(prefix)
	} else {
		out.WriteString(foreground(diffColor, prefix))
	}
	for _, token := range tokens {
		var color string
		switch token.Kind {
		case "keyword":
			color = th.SyntaxKeyword
		case "string":
			color = th.SyntaxString
		case "comment":
			color = th.SyntaxComment
		}
		if color == "" && !opts.LegacyToolDetail {
			color = diffColor
		}
		if end <= len(token.Text) {
			if end > 0 || clipped {
				out.WriteString(foreground(color, token.Text[:end]+ellipsis))
			}
			break
		}
		out.WriteString(foreground(color, token.Text))
		end -= len(token.Text)
	}
	if opts.LegacyToolDetail {
		return foreground(diffColor, out.String())
	}
	return out.String()
}

func foreground(color, text string) string {
	style := lipgloss.NewStyle()
	if color != "" {
		style = style.Foreground(lipgloss.Color(color))
	}
	return style.Render(text)
}

func lineNo(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}
