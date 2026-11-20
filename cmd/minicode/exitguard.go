// exitguard.go — lineSource 的两段式 Ctrl-C 退出守卫(#41):守卫时长注入与
// 读取(SetExitGuard/guardDuration)、武装与撤销(armExit/disarmExit)、
// 提示消失与展示(clearExitHint/showHint)。exitGuard 状态机本体在 ctrlc.go。
// 代码自 linesource.go 原样搬来,零逻辑改动。
// (评审 P1 拆分:AGENTS.md >800 行不再加新功能)
package main

import (
	"fmt"
	"time"
)

// SetExitGuard #41:[ui].exit_guard_ms 注入;<=0 用默认 2000ms。
func (s *lineSource) SetExitGuard(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d > 0 {
		s.guardMs = d
	}
}

func (s *lineSource) guardDuration() time.Duration {
	if s.guardMs > 0 {
		return s.guardMs
	}
	return 2 * time.Second
}

// armExit 武装/消费退出守卫并更新提示。二次确认投递 exits,主循环统一经
// screen.Teardown 收尾;未确认则显示提示,窗口到期由 clearExitHint 复位。
func (s *lineSource) armExit(hint string) {
	s.mu.Lock()
	d := s.guardDuration()
	exit := s.exitGuard.press(time.Now(), d)
	if s.hintTimer != nil {
		s.hintTimer.Stop()
	}
	s.mu.Unlock()

	if exit {
		select {
		case s.exits <- struct{}{}:
		default:
		}
		return
	}
	s.showHint(hint)
	s.mu.Lock()
	s.hintTimer = time.AfterFunc(d, s.clearExitHint)
	s.mu.Unlock()
}

// disarmExit 打字/提交后撤销待确认的退出守卫并清提示(#41)。
func (s *lineSource) disarmExit() {
	s.mu.Lock()
	if !s.exitGuard.armed {
		s.mu.Unlock()
		return
	}
	s.exitGuard.disarm()
	if s.hintTimer != nil {
		s.hintTimer.Stop()
		s.hintTimer = nil
	}
	s.mu.Unlock()
	if s.box != nil {
		s.box.SetHint("")
	}
}

// clearExitHint 守卫窗口到期:提示消失,状态回到初始态。
func (s *lineSource) clearExitHint() {
	s.mu.Lock()
	s.exitGuard.disarm()
	s.mu.Unlock()
	if s.box != nil {
		s.box.SetHint("")
	}
}

// showHint 把一次性提示写进输入框底栏(经 hint 快照,读循环只读);无框
// (line-mode)退回写一行文本——仅 TTY 路径,非 TTY 不产生任何字节。
func (s *lineSource) showHint(hint string) {
	if s.box != nil && s.box.IsActive() {
		s.box.SetHint(hint)
		return
	}
	fmt.Fprint(s.out, "  "+hint+"\n")
}
