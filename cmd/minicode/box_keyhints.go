// box_keyhints.go — 输入框底边框键位提示(#71 / 规格 #67)。2026-11-23 撤掉
// 框底独立键位行后键位入口只剩空缓冲的 ?,发现性变差;维护者翻案:固定
// 四条提示嵌进底边框右端,不占行(输入框仍 3 行,滚动区几何不变)。
package main

import (
	"strings"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/tui"
)

// hintAction 一条可改绑的提示:action 名 + 条目短标签(标签是提示自己的,
// 只有键名与 ? 面板同源)。
type hintAction struct{ action, label string }

// hintActions 提示里三个可改绑动作,顺序即提示序。键名经 keyLabelFor 取该
// 动作的当前绑定(跟随 [keys])。函数而非包级变量:每帧返回新切片,
// 不新增可变全局(评审 #71)。
func hintActions() []hintAction {
	return []hintAction{
		{"help", "键位面板"},
		{"mode", "切换档位"},
		{"tool_view", "工具输出"},
	}
}

// hintFixed 不可改绑的固定条目:终端原生手势(Shift+拖拽绕过鼠标上报选字),
// 程序不发任何序列,只做说明;措辞与键位表 keyGlobal 组的
// 「Shift+拖拽 选字(固定布局)」一行一致。
const hintFixed = "Shift+拖拽 选字"

// SetKeyHints [ui].show_key_hints(#71 重新成为有效开关):装配期按配置设一次。
func (b *inputBox) SetKeyHints(on bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.keyHints = on
}

// borderHints 底边框提示条目;无固定布局(line-mode)或开关关闭时为 nil。
// 调用方须持 b.mu。
func (b *inputBox) borderHints() []string {
	if !b.keyHints || b.alt == nil {
		return nil
	}
	var out []string
	for _, h := range hintActions() {
		out = append(out, keyLabelFor(h.action)+" "+h.label)
	}
	return append(out, hintFixed)
}

// bottomBorder 底边框一行:╰── 提示 ╯ 形态,提示右对齐——左侧至少 1 格横线
// 加 1 格空格,右侧 1 格空格贴右角;整体仍在框边色里(与横线同暗)。
// extra 是内容溢出的 … 标记,落在右侧空格与右角之间(与顶边 … 同在最右)。
// hints 为空即纯横线,字节与从前一致。
func bottomBorder(cs frameCharset, inner int, hints []string, extra string) string {
	total := inner + 2
	plain := cs.botL + strings.Repeat(cs.h, total-uniseg.StringWidth(extra)) + extra + cs.botR
	if len(hints) == 0 {
		return plain
	}
	// 预算 = 总宽 − … − 左侧横线 1 格 − 左右空格 2 格:阈值宽度上也要给
	// 左角留出一格横线(评审 #71:原先预算多算 1 格,四条齐全时左角直接贴提示)。
	hints = tui.FitHints(hints, total-uniseg.StringWidth(extra)-3) // 规则住在 tui 根包,与欢迎卡提示行共用(#93)
	if len(hints) == 0 {
		return plain
	}
	text := strings.Join(hints, "  ")
	fill := total - uniseg.StringWidth(text) - 2 - uniseg.StringWidth(extra)
	return cs.botL + strings.Repeat(cs.h, fill) + " " + text + " " + extra + cs.botR
}

// topRule 方案 A 顶细横线（无左右边角）：纯细线，可选嵌入标签与上滚标记。
func topRule(width int, label, extra string) string {
	if width < 2 {
		width = 2
	}
	extraW := uniseg.StringWidth(extra)
	if label == "" {
		return strings.Repeat("─", max(0, width-extraW)) + extra
	}
	tag := " " + label + " "
	tagW := uniseg.StringWidth(tag)
	fill := width - 2 - tagW - extraW
	if fill < 0 {
		return strings.Repeat("─", max(0, width-extraW)) + extra
	}
	return "─" + tag + strings.Repeat("─", fill) + extra
}

// bottomRule 方案 A 底细横线（无左右边角）：右对齐极简提示，杜绝宽字符右角错位。
func bottomRule(width int, hints []string, extra string) string {
	if width < 2 {
		width = 2
	}
	extraW := uniseg.StringWidth(extra)
	plain := strings.Repeat("─", max(0, width-extraW)) + extra
	if len(hints) == 0 {
		return plain
	}
	hints = tui.FitHints(hints, width-extraW-3)
	if len(hints) == 0 {
		return plain
	}
	text := strings.Join(hints, "  ")
	fill := width - uniseg.StringWidth(text) - 1 - extraW
	if extraW > 0 {
		fill--
	}
	if fill < 1 {
		return plain
	}
	if extraW > 0 {
		return strings.Repeat("─", fill) + " " + text + " " + extra
	}
	return strings.Repeat("─", fill) + " " + text
}
