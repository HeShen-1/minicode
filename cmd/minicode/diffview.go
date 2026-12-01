// #97:全屏 diff 宿主管事件和帧,差异行由 diffrender 组件计算。
package main

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/syntax"
	"github.com/HeShen-1/minicode/internal/tui/diffrender"
)

// runDiffViewer 全屏 diff 查看器(#50):↑↓ 滚动,z 折叠/展开全部,q/Esc/⏎ 退出。
// 大 diff 的虚拟滚动由 renderViewer 的 offset 窗口天然支持——只画可见行。
func runDiffViewer(s *screen, src *lineSource, oldText, newText string, path string) {
	events := src.BeginOverlay()
	defer src.EndOverlay()
	s.BeginFullscreen()
	defer s.EndFullscreen()
	runDiffViewerLoop(s, src, events, nil, oldText, newText, path)
}

// runDiffViewerLoop 是查看器本体:事件来自调用方给的通道,全屏进出也归
// 调用方。overlay 与 fullscreen 都不是栈——全场 transcript 查看器的 d 若再
// 套一层 runDiffViewer,内层 EndOverlay 会关掉外层的按键路由,EndFullscreen
// 还会把 REPL 滚动区设回来;回来后按键全漏进输入框,查看器只剩画面(#65
// 复核实测)。已持有两者的调用方直接调这一层。
//
// resizes 非 nil 时终端改窗即重画:全场查看器把自己的改窗通知传进来,
// diff 开着时缩窗不用等按键;权限模态那条路径传 nil,通知照旧留给主循环。
func runDiffViewerLoop(s *screen, src *lineSource, events <-chan inputEvent, resizes <-chan struct{}, oldText, newText string, path string) {
	opts := diffrender.Options{Theme: currentViewerTheme(), Lang: syntax.Lang(path), WithNo: true}
	out := s.writer()

	expand := false
	offset := 0
	draw := func() {
		parse := diff.Parse
		if expand {
			parse = diff.ParseAll
		}
		lines := diffrender.Render(parse(oldText, newText), opts)
		s.BeginFrame()
		defer s.EndFrame()
		name := "diff ±3 上下文"
		if expand {
			name = "diff 全文"
		}
		w, h := src.Width(), src.Height()
		frame := renderViewerWithTheme(opts.Theme, []viewTab{{Name: name, Lines: lines}}, 0, offset, w, h)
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
func runDiffViewerText(s *screen, src *lineSource, text, path string) {
	events := src.BeginOverlay()
	defer src.EndOverlay()
	out := s.writer()
	s.BeginFullscreen()
	defer s.EndFullscreen()

	opts := diffrender.Options{Theme: currentViewerTheme(), Lang: syntax.Lang(path), WithNo: true}
	parsed := diff.ParseText(text)
	offset := 0
	draw := func() {
		lines := diffrender.Render(parsed, opts)
		s.BeginFrame()
		defer s.EndFrame()
		w, h := src.Width(), src.Height()
		fmt.Fprint(out, viewerFrame(renderViewerWithTheme(opts.Theme, []viewTab{{Name: "diff · z 行号", Lines: lines}}, 0, offset, w, h)))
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
				opts.WithNo = !opts.WithNo
				draw()
			case "q", "Q":
				return
			}
		case evEsc, evEOF, evCtrlC, evLine:
			return
		}
	}
}
