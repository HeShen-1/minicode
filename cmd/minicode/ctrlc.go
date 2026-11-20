// ctrlc.go — 两段式 Ctrl-C 的纯判定与退出守卫(#33 票 4 / #41)。
//
// Ctrl-C 在 cbreak 下关掉 ISIG 后作为普通字节进 inputParser,出 evCtrlC 事件,
// 与 Esc 共用「分层取消」的肌肉记忆。分级语义收在一个纯函数里,可单测:
//
//  1. 有层(模态/菜单/子框/数轴)开着 → 取消当前层,不退出;
//  2. agent 运行中 → 打断本回合,不退出;
//  3. 空闲且缓冲非空 → 清空缓冲(草稿不进历史),提示再按退出;
//  4. 空闲且缓冲为空 → 提示再按一次退出,守卫窗口内二次确认才退出。
//
// exitGuard 是独立的计时状态,now 由调用方注入,测试不依赖真实时钟。
package main

import "time"

// ctrlCState 是分级判定所需的全部输入快照(纯数据,调用方在锁内取齐)。
type ctrlCState struct {
	LayerOpen   bool // 模态/菜单/子框/数轴开着(查看器/搜索/权限由解析器路由,不进这里)
	Running     bool // agent 正在干活
	BufferEmpty bool // 编辑缓冲为空
}

// ctrlCAction 是 Ctrl-C 在该状态下唯一的动作。
type ctrlCAction uint8

const (
	ctrlCNoop        ctrlCAction = iota
	ctrlCCancelLayer             // 取消当前层(等同 Esc)
	ctrlCInterrupt               // 打断本回合
	ctrlCClearBuffer             // 清空缓冲并武装退出守卫
	ctrlCExitGuard               // 直接武装退出守卫
)

// decideCtrlC 三态分级判定(纯函数):层 > 运行 > 缓冲。层开着时无论是否
// 运行都先取消层——权限模态期间 agent 正阻塞,但此刻用户意图是「关掉这个框」。
func decideCtrlC(s ctrlCState) ctrlCAction {
	switch {
	case s.LayerOpen:
		return ctrlCCancelLayer
	case s.Running:
		return ctrlCInterrupt
	case s.BufferEmpty:
		return ctrlCExitGuard
	default:
		return ctrlCClearBuffer
	}
}

// exitGuard 两段式退出的计时状态。armed=true 表示已经提示过一次,
// 窗口内再次 press 才返回 true(退出);超时自动失能回到初始态。
type exitGuard struct {
	armed bool
	at    time.Time
}

// press 记录一次按键:窗口内二次确认返回 true 并复位;否则(重新)武装。
func (g *exitGuard) press(now time.Time, window time.Duration) bool {
	if g.armed && now.Sub(g.at) <= window {
		g.armed = false // 二次确认:退出
		return true
	}
	g.armed = true
	g.at = now
	return false
}

// expire 在 now 相对上次按键已超窗时失能并返回 true(提示该消失了);
// 未超窗返回 false,不动状态。
func (g *exitGuard) expire(now time.Time, window time.Duration) bool {
	if g.armed && now.Sub(g.at) > window {
		g.armed = false
		return true
	}
	return false
}

func (g *exitGuard) disarm() { g.armed = false }
