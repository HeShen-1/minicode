// REPL 行源 · 提交行派发(#24 / v3 编辑器)。从 linesource.go 拆出(文件过 800 行红线,
// AGENTS.md「模块规模」):evLine 是 dispatch 里最长的一支,自成一组规则——
// 数轴/子框优先落选、图片批次定型、收框或 KeepBox、写历史、忙时入队。

package main

import "time"

// dispatchLine 处理提交事件(evLine)。
//
// 优先级:数轴 > 子框 > 普通提交。普通提交依次:held 行定型(#64)→ 菜单选中
// 替换 → 收框 / alt-screen 下 KeepBox(用户 2026-11-24 定)→ 写历史 →
// 忙时入队(#44C,不进行通道)/ 空闲投 lines。
func (s *lineSource) dispatchLine(e inputEvent) {
	s.disarmExit() // #41:提交即撤销守卫
	s.mu.Lock()    // #58:提交后撤销窗口作废
	s.escUndoAt = time.Time{}
	s.mu.Unlock()
	if s.box != nil && s.box.IsActive() && s.box.GaugeActive() { // 数轴优先(#33)
		if v, ok := s.box.GaugePick(); ok {
			s.mu.Lock()
			s.parser.ClearBuffer()
			s.mu.Unlock()
			s.box.CollapseQuiet() // 已回显过命令名,选档不再打第二行
			s.pick(v)
			return
		}
	}
	if s.box != nil && s.box.IsActive() && s.box.PickerActive() {
		if v, ok := s.box.PickerPick(); ok {
			s.mu.Lock()
			s.parser.ClearBuffer() // 缓冲里的 "/resume" 一并清掉
			s.mu.Unlock()
			s.box.CollapseQuiet() // 已回显过命令名,选候选不再打第二行
			s.pick(v)
			return
		}
	}
	text, display := e.Text, e.Display
	if e.held { // #64:同批前方有图片事件,@ 引用已插进缓冲,这时才定型
		s.mu.Lock()
		text, display = s.parser.takeLine()
		s.mu.Unlock()
	}
	if display == "" {
		display = text
	}
	if s.box != nil && s.box.IsActive() {
		if name, ok := s.box.TakeSelected(e.Text); ok {
			text, display = name, name
		}
	}
	s.history.add(text)
	s.histIdx = s.history.len()
	s.histDraft = ""
	if s.IsRunning() && s.EnqueueIfRunning(text) { // #44C:忙时 Enter = 入队(不 steering),输入行清空
		// #65:入队不回显。消息还没发给模型,当场回显会插在上一问的回答中间,
		// 读起来像已经问过;它只出现在队列行里,真正发出去时才按普通提交回显
		// (见 repl 的 EchoQueued)。EnqueueIfRunning 在锁内复核 running:回合
		// 恰好在此刻收口就落空,下面照普通提交走。
		if s.box != nil && s.box.IsActive() {
			// 框常驻(用户 2026-11-24):入队后缓冲已清,重画空框
			s.box.Redraw("", 0)
		} else if s.box != nil {
			s.box.ClearDraft()
		}
		return
	}
	if s.box != nil && s.box.IsActive() {
		// #65:首问提交即收起欢迎字标,把正文行还给滚动区。
		// line-mode / 无字标时 no-op,plain 字节契约不动。
		s.box.CollapseBanner()
		// 用户 2026-11-24 定:alt-screen 下提交不收框——agent 干活期间
		// 输入框留在底部,可预打字(Claude Code 同形态);line-mode 维持 Collapse。
		if s.box.InAlt() {
			s.box.KeepBox(display) // 回显折叠为 chip(#40);落盘/模型仍拿完整原文
		} else {
			s.box.Collapse(display)
		}
	}
	s.lines <- text
}
