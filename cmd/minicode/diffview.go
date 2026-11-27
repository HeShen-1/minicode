// diffview.go — #50 diff 的单一渲染实现与全屏查看器。
// 权限摘要、write/edit 工具块展开、Ctrl+O 查看器、全屏查看器四处共用 renderDiff*。
package main

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/syntax"
)

// diffSyntaxLang #56:全屏 diff 查看器按文件路径推词法语言(白名单外空串)。
// 查看器是单线程全屏独占,包级变量足够;进入时设、退出时还原。
var diffSyntaxLang string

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
	// #56:关键字/字符串/注释令牌叠在 diff 令牌之上;lang 空或 plain 无色时原样。
	body := statusTheme.HighlightSyntax(l.Text, diffSyntaxLang)
	return gutter + fgStyle(color).Render(prefix+body)
}

func diffNo(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprint(n)
}

// renderDiff 把两条原文渲染成行(#50:单一实现)。expand=true 用 ParseAll 不折叠。
func renderDiff(oldText, newText string, expand, withNo bool, path ...string) []string {
	prevLang := diffSyntaxLang
	if len(path) > 0 {
		diffSyntaxLang = syntax.Lang(path[0])
	} else {
		diffSyntaxLang = ""
	}
	defer func() { diffSyntaxLang = prevLang }()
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
// 结构化行(#50):按前缀识别 +/-/空格,行号按各自侧递增;@@ 头按声明的起点
// 重置两侧行号。评审修复:「…」跳行代表的行数从文本里恢复不出来,跳行之后
// 的行号不再标注(留空栏,不给错数),直到出现下一个 @@ 头重新锚定。
func diffLinesFromText(text string) []diff.Line {
	if text == "" {
		return nil
	}
	raws := strings.Split(text, "\n")
	if n := len(raws); n > 0 && raws[n-1] == "" && strings.HasSuffix(text, "\n") {
		raws = raws[:n-1] // 末尾换行不是一行
	}
	var out []diff.Line
	oldNo, newNo := 1, 1
	known := true // 行号是否还可推:遇到 … 置假,@@ 头重新锚定
	for _, raw := range raws {
		l := diff.Line{Kind: ' ', Text: raw, OldNo: oldNo, NewNo: newNo}
		switch {
		case strings.HasPrefix(raw, "@@"):
			if o, n, ok := parseHunkHeader(raw); ok {
				oldNo, newNo, known = o, n, true
			}
			l.Kind, l.Text, l.OldNo, l.NewNo = '@', raw, 0, 0
		case strings.HasPrefix(raw, "…"):
			l.Kind, l.Text, l.OldNo, l.NewNo = '~', raw, 0, 0
			known = false
		case len(raw) > 0 && raw[0] == '+':
			l.Kind, l.Text, l.OldNo, l.NewNo = '+', raw[1:], 0, newNo
			newNo++
		case len(raw) > 0 && raw[0] == '-':
			l.Kind, l.Text, l.OldNo, l.NewNo = '-', raw[1:], oldNo, 0
			oldNo++
		default:
			oldNo++
			newNo++
		}
		if !known && l.Kind != '@' && l.Kind != '~' {
			l.OldNo, l.NewNo = 0, 0 // 不可推的行号:空栏,绝不给错数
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

// parseHunkHeader 解析 @@ -a[,b] +c[,d] @@ 头声明的两侧行号起点。
// Sscanf 会被 ",b" 截断格式匹配,这里手动切。
func parseHunkHeader(raw string) (oldNo, newNo int, ok bool) {
	rest := strings.TrimPrefix(raw, "@@")
	i := strings.Index(rest, "-")
	j := strings.Index(rest, "+")
	if i < 0 || j <= i {
		return 0, 0, false
	}
	o, err1 := strconv.Atoi(strings.SplitN(strings.TrimSpace(rest[i+1:j]), ",", 2)[0])
	n, err2 := strconv.Atoi(strings.SplitN(strings.TrimSpace(rest[j+1:]), ",", 2)[0])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return o, n, true
}

// runDiffViewer 全屏 diff 查看器(#50):↑↓ 滚动,z 折叠/展开全部,q/Esc/⏎ 退出。
// 大 diff 的虚拟滚动由 renderViewer 的 offset 窗口天然支持——只画可见行。
func runDiffViewer(s *screen, src *lineSource, oldText, newText string, path ...string) {
	events := src.BeginOverlay()
	defer src.EndOverlay()
	s.BeginFullscreen()
	defer s.EndFullscreen()
	runDiffViewerLoop(s, src, events, nil, oldText, newText, path...)
}

// runDiffViewerLoop 是查看器本体:事件来自调用方给的通道,全屏进出也归
// 调用方。overlay 与 fullscreen 都不是栈——全场 transcript 查看器的 d 若再
// 套一层 runDiffViewer,内层 EndOverlay 会关掉外层的按键路由,EndFullscreen
// 还会把 REPL 滚动区设回来;回来后按键全漏进输入框,查看器只剩画面(#65
// 复核实测)。已持有两者的调用方直接调这一层。
//
// resizes 非 nil 时终端改窗即重画:全场查看器把自己的改窗通知传进来,
// diff 开着时缩窗不用等按键;权限模态那条路径传 nil,通知照旧留给主循环。
func runDiffViewerLoop(s *screen, src *lineSource, events <-chan inputEvent, resizes <-chan struct{}, oldText, newText string, path ...string) {
	prevLang := diffSyntaxLang
	if len(path) > 0 {
		diffSyntaxLang = syntax.Lang(path[0])
	} else {
		diffSyntaxLang = ""
	}
	defer func() { diffSyntaxLang = prevLang }()
	out := s.writer()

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
	for {
		ev, ok := inputEvent{}, false
		select {
		case ev, ok = <-events:
			if !ok {
				return
			}
		case <-resizes:
			// 改窗(#65):draw 每次都按当前终端尺寸取窗口,重画即跟随;展开态
			// 与滚动位置不动。
			draw()
			continue
		}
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
		case evWheel: // 滚轮:按格滚行,上翻不出顶
			offset += ev.Lines
			if offset < 0 {
				offset = 0
			}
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

// runDiffViewerText 从现成 diff 字符串打开查看器(无原文时的回退入口)。
// 评审修复:文本视图没有原文可 ParseAll,z 无法「展开」——真实入口(权限
// 模态)现已带 Old/New 走 runDiffViewer;这里 z 改为切行号栏并如实标名,
// 不再挂「z 展开」的空头承诺。
func runDiffViewerText(s *screen, src *lineSource, text string) {
	events := src.BeginOverlay()
	defer src.EndOverlay()
	out := s.writer()
	s.BeginFullscreen()
	defer s.EndFullscreen()

	showNo, offset := true, 0
	draw := func() {
		lines := renderDiffText(text, showNo)
		s.BeginFrame()
		defer s.EndFrame()
		w, h := src.Width(), src.Height()
		fmt.Fprint(out, viewerFrame(renderViewer([]viewTab{{Name: "diff · z 行号", Lines: lines}}, 0, offset, w, h)))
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
				showNo = !showNo
				draw()
			case "q", "Q":
				return
			}
		case evEsc, evEOF, evCtrlC, evLine:
			return
		}
	}
}

// diffTokenStyle 供测试/工具块展开复用:同一主题的 add 色。
func diffTokenStyle() lipgloss.Style { return fgStyle(statusTheme.DiffAdd) }
