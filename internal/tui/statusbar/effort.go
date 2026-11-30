package statusbar

import "charm.land/lipgloss/v2"

// effortColor 档位语义色(跨主题统一:思考程度是语义,不是主题装饰)。
// 导出:输入框数轴与查看器 effort 档位(#33)与状态行共用同一份色表。
func EffortColor(level string) string {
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

// effortFrames 旋转帧(顺时针)。字符串常量而非切片变量:组件包不持包级
// 可变状态(ADR-0001)。
const effortFrames = "◐◓◑◒"

// EffortFrame 第 i 帧字符(负/越界安全)。导出理由同 EffortColor。
func EffortFrame(i int) string {
	frames := []rune(effortFrames)
	if len(frames) == 0 {
		return ""
	}
	return string(frames[((i%len(frames))+len(frames))%len(frames)])
}

// renderEffortSeg 渲染 effort 段(带帧):off 返回空串。
func renderEffortSeg(level string, frame int) string {
	if level == "" || level == "off" {
		return ""
	}
	st := lipgloss.NewStyle()
	if c := EffortColor(level); c != "" {
		st = st.Foreground(lipgloss.Color(c))
	}
	return st.Render("effort " + EffortFrame(frame) + " " + level)
}
