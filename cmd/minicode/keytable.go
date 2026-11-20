// keytable.go — 键位的单一事实来源(#42 / #33 票 5)。仿 slash_table.go:
// ? 面板、框底上下文键位行、/help 的键位段、查看器图例全部读这一张表,
// 不出现第二份清单。后续编辑器/查看器票的新键也登记到这里。
package main

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/theme"
)

// keyKind 键位分组。顺序即面板展示序。
type keyKind int

const (
	keyGlobal     keyKind = iota // 全局
	keyEdit                      // 编辑
	keyHistory                   // 历史
	keyReview                    // 回看
	keyTool                      // 工具
	keyPermission                // 权限
	keyViewer                    // 查看器
	keyMenu                      // 菜单/子框(上下文键位行用)
	keyKindCount
)

func (k keyKind) label() string {
	switch k {
	case keyGlobal:
		return "全局"
	case keyEdit:
		return "编辑"
	case keyHistory:
		return "历史"
	case keyReview:
		return "回看"
	case keyTool:
		return "工具"
	case keyPermission:
		return "权限"
	case keyViewer:
		return "查看器"
	default:
		return "菜单"
	}
}

// keyBinding 一条键位:Kind 分组、Key 键名、Desc 说明。
type keyBinding struct {
	Kind keyKind
	Key  string
	Desc string
}

// keyBindingTable 全部键位。新增键位只改这里,所有出口自动跟随。
func keyBindingTable() []keyBinding {
	return []keyBinding{
		// 全局
		{keyGlobal, "?", "快捷键面板(仅空缓冲)"},
		{keyGlobal, "Enter", "提交"},
		{keyGlobal, "Shift+Tab", "切换权限档位"},
		{keyGlobal, "Ctrl-C", "打断 / 清空 / 两段式退出"},
		{keyGlobal, "Ctrl-L", "整屏重画"},
		{keyGlobal, "Esc", "取消当前层 / 打断"},
		{keyGlobal, "Esc Esc", "空闲空缓冲连按:撤销一问(#58)"},
		{keyGlobal, "! / !!", "shell 模式 / 重复上一条(@、! 均见 /help)"},
		// 编辑
		{keyEdit, "← →", "光标左右移动"},
		{keyEdit, "Home/End · Ctrl-A/E", "行首 / 行尾"},
		{keyEdit, "Backspace / Delete", "删前 / 删后一字"},
		{keyEdit, "Ctrl-W / Ctrl-U / Ctrl-K", "删词 / 删至行首 / 删至行尾"},
		{keyEdit, "Ctrl-J / Shift+Enter", "插入换行"},
		{keyEdit, "Alt+Enter", "插入换行(kitty 协议未开时的兜底)"},
		{keyEdit, "\\+Enter", "行尾续行"},
		{keyEdit, "Alt+B / Alt+F", "光标左移 / 右移一词"},
		{keyEdit, "Alt+D / Alt+Backspace", "删右侧 / 左侧一词"},
		{keyEdit, "Ctrl-/ · Alt-/", "撤销 / 重做"},
		{keyEdit, "Ctrl-G", "外部编辑器改写缓冲"},
		{keyEdit, "Tab", "斜杠命令补全"},
		{keyEdit, "队列 ↑↓ / Del", "agent 忙时选中队列项 / 删除"},
		// 历史
		{keyHistory, "↑ ↓", "提示历史"},
		{keyHistory, "Ctrl-R", "反向搜索历史"},
		{keyHistory, "⏎ / Esc", "搜索中采用 / 取消"},
		// 回看
		{keyReview, "PgUp / PgDn", "回看翻页"},
		{keyReview, "打字", "回到实时"},
		// 工具
		{keyTool, "Ctrl-O", "展开 / 收起最近工具输出"},
		{keyTool, "Ctrl-T", "全屏 todo 面板(#47)"},
		// 权限
		{keyPermission, "y / a / n", "允许一次 / 总是 / 拒绝"},
		{keyPermission, "↑ ↓", "选择"},
		{keyPermission, "Esc", "拒绝"},
		// 查看器
		{keyViewer, "← →", "切换 tab"},
		{keyViewer, "↑ ↓ / PgUp/PgDn", "滚动"},
		{keyViewer, "/ · n/N", "搜索 / 下一个 / 上一个"},
		{keyViewer, "q / Esc", "退出"},
		{keyViewer, "⏎ / 空格", "展开 / 收起选中块"},
		{keyViewer, "d", "展开 write/edit 的 diff(#50)"},
		{keyViewer, "z", "diff 全文 / 折叠切换(#50)"},
		{keyViewer, "[", "全文灌回原生 scrollback,会话转 line-mode(#43)"},
		{keyViewer, "v", "导出 transcript 到 $EDITOR(#43)"},
		// 菜单
		{keyMenu, "↑ ↓", "选择"},
		{keyMenu, "Tab / Enter", "补全 / 采用"},
		{keyMenu, "Esc", "收起"},
	}
}

// bindingsForKind 取某组键位(保持表内顺序)。
func bindingsForKind(k keyKind) []keyBinding {
	var out []keyBinding
	for _, b := range keyBindingTable() {
		if b.Kind == k {
			out = append(out, b)
		}
	}
	return out
}

// keycapStyle 键帽样式:主题有 MenuKeycapColor 用它,plain 无色。
func keycapStyle(th theme.Theme) lipgloss.Style {
	st := lipgloss.NewStyle()
	if th.MenuKeycapColor != "" {
		st = st.Foreground(lipgloss.Color(th.MenuKeycapColor))
	}
	return st
}

// keyDescStyle 说明文字样式:主题有 Dim 色用色,plain 走 faint 属性。
func keyDescStyle(th theme.Theme) lipgloss.Style {
	st := lipgloss.NewStyle()
	if th.Colors.Dim != "" {
		st = st.Foreground(lipgloss.Color(th.Colors.Dim))
	} else if th.FaintAttr {
		st = st.Faint(true)
	}
	return st
}

// keyPanelLines 面板内容:按 Kind 分组渲染,标题用 Accent,键名用键帽色,
// 说明用 Dim。纯函数(读 statusTheme 快照),测试无需终端。
func keyPanelLines() []string {
	acc := lipgloss.NewStyle()
	if statusTheme.Colors.Accent != "" {
		acc = acc.Foreground(lipgloss.Color(statusTheme.Colors.Accent))
	}
	cap, desc := keycapStyle(statusTheme), keyDescStyle(statusTheme)
	var lines []string
	for k := keyKind(0); k < keyKindCount; k++ {
		entries := bindingsForKind(k)
		if len(entries) == 0 {
			continue
		}
		lines = append(lines, "", acc.Render("  "+k.label()))
		for _, b := range entries {
			lines = append(lines, "    "+cap.Render(padKey(displayKeyLabel(b.Key)))+"  "+desc.Render(b.Desc))
		}
	}
	return lines
}

// padKey 键名右侧补到固定列,分组内对齐;按显示宽算,CJK 不劈开。
func padKey(s string) string {
	const w = 22
	n := w - len([]rune(s))
	if n < 1 {
		return s + " "
	}
	return s + strings.Repeat(" ", n)
}

// keyContext 框底键位行的上下文。内容全部从 keyBindingTable 派生,不写第二份清单。
type keyContext int

const (
	keyCtxIdle   keyContext = iota // 空闲空缓冲
	keyCtxTyping                   // 正在打字
	keyCtxMenu                     // 菜单/子框/数轴
	keyCtxBusy                     // agent 忙
	keyCtxReview                   // 回看中
)

// keyHintsEnabled 键位行总开关([ui].show_key_hints,默认 true);程序启动装配期设一次。
var keyHintsEnabled = true

type keySelector struct {
	kind keyKind
	key  string
}

// contextKeyHint 按上下文挑一组键位渲染成一行(键帽色 + 暗色说明 #42)。
func contextKeyHint(ctx keyContext, th theme.Theme) string {
	if !keyHintsEnabled {
		return ""
	}
	var want []keySelector
	switch ctx {
	case keyCtxIdle:
		want = []keySelector{{keyGlobal, "?"}, {keyGlobal, "Enter"}, {keyGlobal, "Shift+Tab"}, {keyGlobal, "Ctrl-C"}}
	case keyCtxTyping:
		want = []keySelector{{keyEdit, "← →"}, {keyEdit, "Home/End · Ctrl-A/E"}, {keyEdit, "Ctrl-J / Shift+Enter"}, {keyGlobal, "Enter"}}
	case keyCtxMenu:
		want = []keySelector{{keyMenu, "↑ ↓"}, {keyMenu, "Tab / Enter"}, {keyMenu, "Esc"}}
	case keyCtxBusy:
		want = []keySelector{{keyGlobal, "Esc"}, {keyGlobal, "Ctrl-C"}}
	case keyCtxReview:
		want = []keySelector{{keyReview, "PgUp / PgDn"}, {keyReview, "打字"}}
	}
	byKey := make(map[keySelector]string)
	for _, b := range keyBindingTable() {
		byKey[keySelector{b.Kind, b.Key}] = b.Desc
	}
	cap, desc := keycapStyle(th), keyDescStyle(th)
	sep := desc.Render(" · ")
	var parts []string
	for _, w := range want {
		if d, ok := byKey[w]; ok {
			parts = append(parts, cap.Render(displayKeyLabel(w.key))+desc.Render(" "+d))
		}
	}
	return strings.Join(parts, sep)
}

// helpKeyLines /help 的键位段(与面板同源,只是纯文本短说明)。
func helpKeyLines() []string {
	var lines []string
	for k := keyKind(0); k < keyKindCount; k++ {
		entries := bindingsForKind(k)
		if len(entries) == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("  %s", k.label()))
		for _, b := range entries {
			lines = append(lines, fmt.Sprintf("    %-22s %s", displayKeyLabel(b.Key), b.Desc))
		}
	}
	return lines
}
