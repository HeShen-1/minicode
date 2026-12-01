// Package diffrender 将结构化差异行渲染为终端行(#97,ADR-0001)。
package diffrender

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/syntax"
	"github.com/HeShen-1/minicode/internal/theme"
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
	noWidth := 0
	if opts.WithNo && opts.Theme.Name != "plain" {
		switch {
		case opts.Width <= 0:
			noWidth = 5 // #97:保留现有全屏查看器的栏宽。
		case opts.Width >= 60:
			noWidth = 1
			for _, line := range lines {
				noWidth = max(noWidth, len(lineNo(line.OldNo)), len(lineNo(line.NewNo)))
			}
		}
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, renderLine(line, opts, noWidth))
	}
	return out
}

func renderLine(line diff.Line, opts Options, noWidth int) string {
	th := opts.Theme
	body := safeText(line.Text, opts.Width > 0)
	if line.Kind == '~' || line.Kind == '@' {
		return fitRow(body, opts.Width, opts.Width, func(fitted string) string {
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
	var gutter string
	if noWidth > 0 {
		gutter = fmt.Sprintf("%*s %*s │ ", noWidth, lineNo(line.OldNo), noWidth, lineNo(line.NewNo))
	}
	gutterWidth := ansi.StringWidth(gutter)
	if opts.Width > 0 && gutterWidth >= opts.Width {
		gutter, gutterWidth = "", 0
	}
	if gutter != "" {
		gutter = foreground(th.DiffLineno, gutter)
	}
	return fitRow(body, opts.Width, opts.Width-gutterWidth-1, func(fitted string) string {
		if th.Name == "plain" {
			return prefix + fitted
		}
		return gutter + renderBody(opts, color, prefix, fitted)
	})
}

// fitRow 以着色后的宽度为准。SGR 可能分开 Unicode 簇,改变实际计宽(#97)。
func fitRow(body string, width, bodyWidth int, format func(string) string) string {
	if width <= 0 {
		return format(body)
	}
	for ; bodyWidth >= 0; bodyWidth-- {
		row := format(fitBody(body, bodyWidth))
		if ansi.StringWidth(row) <= width {
			return row
		}
	}
	return "…"
}

// safeText 阻断原文件控制序列(#97)。无宽度预算时保留旧版 TAB 表现。
func safeText(body string, expandTabs bool) string {
	if expandTabs {
		body = strings.ReplaceAll(body, "\t", "    ")
	}
	body = strings.ReplaceAll(body, "\x1b", "^[")
	return strings.Map(func(r rune) rune {
		if r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, body)
}

// fitBody 在着色前按簇裁剪,计宽与最终终端行使用同一口径(#97)。
func fitBody(body string, width int) string {
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(body) <= width {
		return body
	}
	room := width - 1
	rest := body
	state, end := -1, 0
	for rest != "" {
		var cluster string
		cluster, rest, _, state = uniseg.FirstGraphemeClusterInString(rest, state)
		room -= ansi.StringWidth(cluster)
		if room < 0 {
			break
		}
		end += len(cluster)
	}
	fitted := body[:end] + "…"
	// #97:两套 Unicode 分段表可能不同,整行计宽是预算的最终口径。
	if ansi.StringWidth(fitted) > width {
		return "…"
	}
	return fitted
}

func renderBody(opts Options, diffColor, prefix, body string) string {
	th, lang := opts.Theme, opts.Lang
	if opts.LegacyToolDetail {
		return foreground(diffColor, prefix+th.HighlightSyntax(body, lang))
	}
	if lang == "" || (th.SyntaxKeyword == "" && th.SyntaxString == "" && th.SyntaxComment == "") {
		return foreground(diffColor, prefix+body)
	}
	tokens := syntax.Tokens(body, lang)
	if len(tokens) == 1 && tokens[0].Kind == "plain" {
		return foreground(diffColor, prefix+body)
	}
	// #97:词法段会复位前景,普通段必须显式恢复差异色。
	var out strings.Builder
	out.WriteString(foreground(diffColor, prefix))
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
		if color == "" {
			color = diffColor
		}
		out.WriteString(foreground(color, token.Text))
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
