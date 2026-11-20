// slash_table.go:斜杠命令的单一事实来源(#31 后续:Tab 补全与 / 菜单要
// 与 /help 同一张表,不再各写一份清单)。
package main

import (
	"strings"
)

// slashCmd 一条内置命令:Name 含斜杠;Desc 是 /help 的长说明;Short 是
// 输入框菜单里的短说明(一行塞得下多个)。
type slashCmd struct {
	Name  string
	Desc  string
	Short string
}

// builtinSlashCommandList 内置命令表。顺序即 /help 与菜单的展示序。
func builtinSlashCommandList() []slashCmd {
	return []slashCmd{
		{"/init", "项目根无 AGENTS.md 时,一次 agent 调用扫描项目生成模板;已存在则拒绝覆盖", "生成项目指令"},
		{"/new", "开新会话:清空对话历史,下一个问题落进全新会话文件,token/turn 计数归零", "开新会话"},
		{"/resume", "续聊历史会话:/resume 列出可选,/resume <id或前缀> 就地重建(不重跑副作用)", "续聊会话"},
		{"/rename", "/rename <新名>:会话重命名(≤40 字);列表与 /resume 优先显示新名,原首问降级次行", "重命名会话"},
		{"/continue", "续本项目最近会话(同 minicode -c)", "续最近会话"},
		{"/fork", "当前历史深拷贝到新会话(新 id),当前会话不变;可与 /undo 组合", "分叉会话"},
		{"/undo", "撤销最近一问(事件流追加 restore 事件,连本问触发的压缩一起回退;文件系统不回滚,栈深 10)", "撤销一问"},
		{"/redo", "重做被撤销的一问(redo 后再 undo 仍成立)", "重做一问"},
		{"/sessions", "列出本项目历史会话(同 minicode sessions)", "会话列表"},
		{"/status", "全屏面板:运行状态/用量/总览/模型 四个 tab(←→ 切换,q 退出)", "运行面板"},
		{"/usage", "全屏面板落在用量 tab:近 30 天用量、按天、按模型(同 /status)", "用量面板"},
		{"/tasks", "全屏面板:超时转后台的命令列表(↑↓ 选,k 杀,r 刷新,q 退出)", "后台任务"},
		{"/mcp", "全屏面板:MCP server 状态/工具清单(↑↓ 选,p 预热,s 停止,q 退出);默认全 Ask", "MCP 面板"},
		{"/effort", "思考强度数轴:low/medium/high/xhigh/max(←→ 滑动);/effort off 关闭", "思考强度"},
		{"/model", "选择模型:后端模型清单上下选(● 当前);或 /model <provider 名|模型 id> 直切", "选模型"},
		{"/clear", "清屏并开新会话(同 /new,CC 同名命令)", "清屏新开"},
		{"/export", "当前会话导出为 markdown 文件(沙箱根下)", "导出会话"},
		{"/compact", "手动压缩对话历史为摘要(省上下文)", "压缩历史"},
		{"/theme", "列出全部主题;/theme <名> 热切(内置四款,可在 .minicode.toml [themes.*] 自定义)", "主题热切"},
		{"/help", "列出内置命令(本清单)", "本清单"},
		{"/exit", "退出(同 exit,或等待输入时按 Ctrl-C)", "退出"},
	}
}

// slashCommandList 内置 + 项目命令的同一张表(#55):菜单 / Tab 补全 / /help
// 全部走它,项目命令来源标注「项目」。每问前 reload,增删下一问生效。
func slashCommandList() []slashCmd {
	cmds := builtinSlashCommandList()
	customSlashMu.RLock()
	cmds = append(cmds, customSlashCmds...)
	customSlashMu.RUnlock()
	return cmds
}

// completeSlash 对 "/" 开头且未带参数的缓冲做补全:
// 唯一命中 → 补全名 + 尾随空格;多命中 → 补到最长公共前缀(比缓冲长才算);
// 无命中 / 不在命令上下文 → 原样返回 ok=false(Tab 此时是 no-op,
// 绝不把制表符塞进缓冲)。
func completeSlash(buffer string) (string, bool) {
	if !strings.HasPrefix(buffer, "/") || strings.Contains(buffer, " ") {
		return buffer, false
	}
	var matches []string
	for _, c := range slashCommandList() {
		if strings.HasPrefix(c.Name, buffer) {
			matches = append(matches, c.Name)
		}
	}
	switch len(matches) {
	case 0:
		return buffer, false
	case 1:
		// 不补尾随空格:空格在框里不可见,用户会以为 Tab 没反应(#33 实机反馈)
		return matches[0], true
	}
	prefix := matches[0]
	for _, m := range matches[1:] {
		for !strings.HasPrefix(m, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}
	if prefix == buffer {
		return buffer, false // 公共前缀没比缓冲长:没有可补的
	}
	return prefix, true
}

// slashMenuEntries 输入框菜单条目:"/" 开头且未带参数时按前缀过滤,
// 返回全部命中(菜单渲染走滚动窗口,↑↓ 可达每一条,#33 反馈)。
func slashMenuEntries(buffer string) []slashCmd {
	if !strings.HasPrefix(buffer, "/") || strings.Contains(buffer, " ") {
		return nil
	}
	var out []slashCmd
	for _, c := range slashCommandList() {
		if strings.HasPrefix(c.Name, buffer) {
			out = append(out, c)
		}
	}
	return out
}
