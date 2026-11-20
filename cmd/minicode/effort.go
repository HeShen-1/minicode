// effort 档位的视觉语言(#33 反馈:不同思考程度不同颜色+动效,参考
// OpenCode/CC 的模型/思考选择器):off=灰、low=青、medium=琥珀、high=品红;
// 开启思考时底栏 effort 段带旋转帧(◐◓◑◒,400ms/帧,ticker 驱动框重画)。
package main

import (
	"charm.land/lipgloss/v2"
	"time"
)

// effortColor 档位语义色(跨主题统一:思考程度是语义,不是主题装饰)。
func effortColor(level string) string {
	switch level {
	case "low":
		return "#5CE0FF"
	case "medium":
		return "#FFC888"
	case "high":
		return "#FF60FF"
	case "xhigh":
		return "#FF8CAC"
	case "max":
		return "#FF5555"
	}
	return "" // off/空:不着色(段本身也隐藏)
}

// effortFrames 旋转帧(顺时针)。
var effortFrames = []string{"◐", "◓", "◑", "◒"}

// effortFrame 第 i 帧字符(负/越界安全)。
func effortFrame(i int) string {
	if len(effortFrames) == 0 {
		return ""
	}
	return effortFrames[((i%len(effortFrames))+len(effortFrames))%len(effortFrames)]
}

// effortDepthLabel 数轴选中档的思考程度说明行:effort 只表达"想多深",
// 不是 token 预算,也不改上下文窗口——后者永远是模型支持的最大值。
func effortDepthLabel(level string) string {
	switch level {
	case "off":
		return "思考已关闭(/effort low…max 开启)"
	case "low":
		return "思考程度 · 浅"
	case "medium":
		return "思考程度 · 中"
	case "high":
		return "思考程度 · 深"
	case "xhigh":
		return "思考程度 · 更深"
	case "max":
		return "思考程度 · 最深"
	}
	return ""
}

// renderEffortSeg 渲染 effort 段(带帧):off 返回空串。
func renderEffortSeg(level string, frame int) string {
	if level == "" || level == "off" {
		return ""
	}
	st := lipgloss.NewStyle()
	if c := effortColor(level); c != "" {
		st = st.Foreground(lipgloss.Color(c))
	}
	return st.Render("effort " + effortFrame(frame) + " " + level)
}

// startEffortTicker 底栏 effort 段的旋转帧驱动(#33):思考开启时 400ms/帧
// 重画状态行;effort 关且数轴没开则不动。框不在场(非 TTY/无框)返回 nil,
// Redraw 自行 no-op。拆自 repl.go,零逻辑改动;返回的 stop 关闭即停。
func startEffortTicker(bx *inputBox, effortPtr *string, src *lineSource) (stop func()) {
	if bx == nil {
		return nil
	}
	stopTick := make(chan struct{})
	go func() {
		tk := time.NewTicker(400 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stopTick:
				return
			case <-tk.C:
				if (effortPtr == nil || *effortPtr == "" || *effortPtr == "off") && !bx.GaugeActive() {
					continue // effort 关且数轴没开:不动
				}
				effortTick++
				snap, w := bx.StatusSnapshot()
				if w > 0 {
					bx.SetStatusText(renderStatusLineW(snap, w))
					src.ReDrawCurrent()
				}
			}
		}
	}()
	return func() { close(stopTick) }
}
