// effort 档位在宿主侧的职责(#33 反馈):数轴选中档的说明行与底栏 effort 段的
// 旋转帧驱动(◐◓◑◒,400ms/帧,ticker 驱动框重画)。档位色表、帧字符与状态行
// effort 段的渲染随状态栏住在 internal/tui/statusbar(#83)。
package main

import (
	"time"
)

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
