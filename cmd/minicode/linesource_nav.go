// linesource_nav.go — lineSource 派发层的键盘导航:方向键优先级
// (dispatchArrow:数轴 > 子框 > 菜单 > 历史(空缓冲/浏览中)或多行光标)、Home/End
// (dispatchHomeEnd)、Esc 两义(dispatchEsc:关层/清草稿/打断)。
// 代码自 linesource.go 原样搬来,零逻辑改动。
// (评审 P1 拆分:AGENTS.md >800 行不再加新功能)
package main

// dispatchArrow 方向键优先级:数轴 > 子框 > 菜单 > 历史(空缓冲或浏览中)或多行光标。
func (s *lineSource) dispatchArrow(k evKind) {
	// #44C:agent 忙且队列非空时 ↑↓ 选队列项(框此时不在打字态)。
	if s.IsRunning() && s.QueueLen() > 0 && (k == evUp || k == evDown) {
		s.QueueMove(map[bool]int{true: -1, false: 1}[k == evUp])
		return
	}
	if s.box == nil || !s.box.IsActive() {
		return
	}
	s.mu.Lock()
	searching := s.parser.Searching()
	buf, cur := s.parser.View()
	s.mu.Unlock()
	if searching {
		return // 搜索态方向键不翻历史/不动缓冲,搜索词由 parser 独占
	}
	d := 1
	if k == evUp || k == evLeft {
		d = -1
	}
	if s.box.GaugeActive() {
		s.box.GaugeMove(d)
		s.box.Redraw(buf, cur)
		return
	}
	if k == evLeft || k == evRight {
		s.mu.Lock()
		var moved bool
		if s.parser.rich { // 富编辑:←→ 移动光标;行模式只给数轴
			if k == evLeft {
				moved = s.parser.buf.MoveLeft()
			} else {
				moved = s.parser.buf.MoveRight()
			}
			buf, cur = s.parser.View()
		}
		s.mu.Unlock()
		if moved {
			s.box.Redraw(buf, cur)
		}
		return
	}
	switch {
	case s.box.PickerActive():
		s.box.PickerMove(d)
		s.box.Redraw(buf, cur)
	case s.box.MenuOpen(buf, cur) && !s.box.MenuClosed():
		s.box.MoveSel(buf, d, cur)
		s.box.Redraw(buf, cur)
	default:
		// ↑↓ 语义(用户 2026-11-23 定):缓冲为空,或已在翻历史(histIdx 未到尾,
		// 否则从空缓冲进来后只能看最新一条、↓ 也回不去)→ 翻历史;
		// 其余非空缓冲只在逻辑行间移动光标,单行不动(不再落到历史,避免误覆盖草稿)。
		s.mu.Lock()
		buf, cur = s.parser.View()
		browsing := s.histIdx < s.history.len()
		if buf == "" || browsing {
			s.mu.Unlock()
			s.historyMove(d)
			return
		}
		moved := s.parser.buf.MoveVert(d)
		buf, cur = s.parser.View()
		s.mu.Unlock()
		if moved {
			s.box.Redraw(buf, cur)
		}
	}
}

// dispatchHomeEnd Home/End(富编辑):行首/行尾。
func (s *lineSource) dispatchHomeEnd(home bool) {
	if s.box == nil || !s.box.IsActive() {
		return
	}
	s.mu.Lock()
	var moved bool
	if home {
		moved = s.parser.buf.MoveHome()
	} else {
		moved = s.parser.buf.MoveEnd()
	}
	buf, cur := s.parser.View()
	s.mu.Unlock()
	if moved {
		s.box.Redraw(buf, cur)
	}
}

// dispatchEsc Esc 两义(v3 规格):有模态/菜单/子框/数轴 → 关闭;agent 干活中
// → 打断本回合(草稿保留,用户 2026-11-24 定:框常驻后 Esc 不该把预打字吃掉);
// 空闲且输入框有草稿 → 清空。
func (s *lineSource) dispatchEsc() {
	if s.box != nil && s.box.IsActive() {
		s.mu.Lock()
		buf, cur := s.parser.View()
		s.mu.Unlock()
		switch {
		case s.box.GaugeActive():
			s.box.CloseGauge()
			s.box.Redraw(buf, cur)
		case s.box.PickerActive():
			s.box.ClosePicker()
			s.box.Redraw(buf, cur)
		case s.box.MenuOpen(buf, cur) && !s.box.MenuClosed():
			s.box.CloseMenu()
			s.box.Redraw(buf, cur)
		case s.IsRunning():
			// 忙时 Esc = 打断(优先于清草稿):框常驻后打断是更高频的操作
			select {
			case s.interrupts <- struct{}{}:
			default:
			}
		case buf != "":
			s.mu.Lock()
			s.parser.ClearBuffer()
			s.mu.Unlock()
			s.box.Redraw("", 0)
		}
		return
	}
	// 框不在场:只有 agent 真在干活时 Esc 才打断本回合;空闲等待输入时
	// Esc 不产生任何副作用(防止陈旧信号打断下一轮)。
	s.mu.Lock()
	running := s.running
	if running {
		select {
		case s.interrupts <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
}
