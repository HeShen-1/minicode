// diffview.go — #50 diff 的单一渲染实现与全屏查看器。
// 权限摘要、write/edit 工具块展开、Ctrl+O 查看器、全屏查看器四处共用 renderDiff*。
package main

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/diff"
)

// renderDiffLine 把一条结构化 diff 行渲染成带令牌色的文本(#50)。
// plain 主题返回纯前缀字符 + 正文(不出行号栏),逐字节契约不变。
func renderDiffLine(l diff.Line, withNo bool) string {
	if l.Kind == '@' || l.Kind == '~' {
		if statusTheme.Name == "plain" || l.Kind == '~' {
			return l.Text
		}
		return fgStyle(statusTheme.DiffHunk).Render(l.Text)
	}
	prefix, color := " ", statusTheme.DiffContext
	switch l.Kind {
	case '+':
		prefix, color = "+", statusTheme.DiffAdd
	case '-':
		prefix, color = "-", statusTheme.DiffDel
	}
	if statusTheme.Name == "plain" {
		return prefix + l.Text // 纯 +/-/空格字符,无色无行号
	}
	var gutter string
	if withNo {
		gutter = fmt.Sprintf("%5s %5s │ ", diffNo(l.OldNo), diffNo(l.NewNo))
		gutter = fgStyle(statusTheme.DiffLineno).Render(gutter)
	}
	return gutter + fgStyle(color).Render(prefix+l.Text)
}

func diffNo(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprint(n)
}

// renderDiff 把两条原文渲染成行(#50:单一实现)。expand=true 用 ParseAll 不折叠。
func renderDiff(oldText, newText string, expand, withNo bool) []string {
	var parsed []diff.Line
	if expand {
		parsed = diff.ParseAll(oldText, newText)
	} else {
		parsed = diff.Parse(oldText, newText)
	}
	if len(parsed) == 0 {
		return nil
	}
	out := make([]string, 0, len(parsed))
	for _, l := range parsed {
		out = append(out, renderDiffLine(l, withNo))
	}
	return out
}

// diffLinesFromText 把现成的 diff 字符串(权限请求里的 req.Diff)转成带行号的
// 结构化行(#50):按前缀识别 +/-/空格,行号按各自侧递增;@@ 行原样保留。
func diffLinesFromText(text string) []diff.Line {
	if text == "" {
		return nil
	}
	var out []diff.Line
	oldNo, newNo := 1, 1
	for _, raw := range strings.Split(text, "\n") {
		l := diff.Line{Kind: ' ', Text: raw}
		if len(raw) > 0 {
			switch raw[0] {
			case '+':
				l.Kind, l.Text, l.NewNo = '+', raw[1:], newNo
				newNo++
			case '-':
				l.Kind, l.Text, l.OldNo = '-', raw[1:], oldNo
				oldNo++
			case ' ', '@', 0xE2: // 0xE2:省略号 "…" 首字节(UTF-8)
				l.OldNo, l.NewNo = oldNo, newNo
				if raw[0] == '@' {
					l.Kind = '@'
					l.Text = raw
				}
				if strings.HasPrefix(raw, "…") {
					l.Kind = '~'
					l.Text = raw
				}
				oldNo++
				newNo++
			}
		}
		out = append(out, l)
	}
	return out
}

// renderDiffText 把现成 diff 字符串渲染成行(权限模态查看器用)。
func renderDiffText(text string, withNo bool) []string {
	parsed := diffLinesFromText(text)
	out := make([]string, 0, len(parsed))
	for _, l := range parsed {
		out = append(out, renderDiffLine(l, withNo))
	}
	return out
}

// diffSummaryLines 权限模态 ≤3 行摘要(#50:单一渲染实现,复用同一 token)。
func diffSummaryLines(text string) []string {
	lines := renderDiffText(text, false)
	if len(lines) > 3 {
		return lines[:3]
	}
	return lines
}

// runDiffViewer 全屏 diff 查看器(#50):↑↓ 滚动,z 折叠/展开全部,q/Esc/⏎ 退出。
// 大 diff 的虚拟滚动由 renderViewer 的 offset 窗口天然支持——只画可见行。
func runDiffViewer(s *screen, src *lineSource, oldText, newText string) {
	events := src.BeginOverlay()
	defer src.EndOverlay()
	out := s.writer()
	s.BeginFullscreen()
	defer s.EndFullscreen()

	expand := false
	offset := 0
	draw := func() {
		lines := renderDiff(oldText, newText, expand, true)
		s.BeginFrame()
		defer s.EndFrame()
		name := "diff ±3 上下文"
		if expand {
			name = "diff 全文"
		}
		w, h := src.Width(), src.Height()
		frame := renderViewer([]viewTab{{Name: name, Lines: lines}}, 0, offset, w, h)
		fmt.Fprint(out, viewerFrame(frame))
	}
	draw()
	for ev := range events {
		switch ev.Kind {
		case evUp:
			if offset > 0 {
				offset--
				draw()
			}
		case evDown:
			offset++
			draw()
		case evPageUp:
			offset -= max(1, src.Height()-4)
			if offset < 0 {
				offset = 0
			}
			draw()
		case evPageDown:
			offset += max(1, src.Height()-4)
			draw()
		case evEcho:
			switch ev.Text {
			case "z", "Z":
				expand = !expand
				draw()
			case "q", "Q":
				return
			}
		case evEsc, evEOF, evCtrlC, evLine:
			return
		}
	}
}

// runDiffViewerText 从现成 diff 字符串打开查看器(权限模态入口,#50)。
func runDiffViewerText(s *screen, src *lineSource, text string) {
	events := src.BeginOverlay()
	defer src.EndOverlay()
	out := s.writer()
	s.BeginFullscreen()
	defer s.EndFullscreen()

	expand, offset := false, 0
	draw := func() {
		lines := renderDiffText(text, true)
		s.BeginFrame()
		defer s.EndFrame()
		w, h := src.Width(), src.Height()
		fmt.Fprint(out, viewerFrame(renderViewer([]viewTab{{Name: "diff · z 展开", Lines: lines}}, 0, offset, w, h)))
	}
	draw()
	for ev := range events {
		switch ev.Kind {
		case evUp:
			if offset > 0 {
				offset--
				draw()
			}
		case evDown:
			offset++
			draw()
		case evEcho:
			switch ev.Text {
			case "z", "Z":
				expand = !expand
				draw()
			case "q", "Q":
				return
			}
		case evEsc, evEOF, evCtrlC, evLine:
			return
		}
	}
	_ = expand // 文本视图无 ParseAll 可切,保留 z 键位形状
}

// diffTokenStyle 供测试/工具块展开复用:同一主题的 add 色。
func diffTokenStyle() lipgloss.Style { return fgStyle(statusTheme.DiffAdd) }
