// linesource_perm.go — lineSource 的权限模态流:问询挂起/落槌类型
// (permDecision/permWait/permSeq)、问询入口(AskPermission)、按键派发与
// 落槌(dispatchPermission/finishPermission)、打断封印(CancelPermission/
// ResetPermissionAbort/permissionPending)与等待铃去重(stopPermBell)。
// 代码自 linesource.go 原样搬来,零逻辑改动。
// (评审 P1 拆分:AGENTS.md >800 行不再加新功能)
package main

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
)

// permDecision 是权限模态的一次落槌。
type permDecision struct {
	allow  bool
	always bool
}

var permSeq atomic.Uint64

func nextPermSeq() uint64 { return permSeq.Add(1) }

// permWait 是一次挂起的权限问询:问询端阻塞等 ch,读循环收到按键后落槌。
type permWait struct {
	req    permission.Request
	reason string
	ch     chan permDecision
}

// AskPermission 在 alt-screen 里弹权限模态并阻塞等落槌(v3)。
// 由 agent/task goroutine 调用;按键由读循环 dispatch 直接喂给模态,
// 不经过主循环(主循环此时正等 Run 完成)。
func (s *lineSource) AskPermission(req permission.Request, reason string) (bool, bool) {
	s.mu.Lock()
	if s.permAbort { // 本轮已打断:不再弹第二次
		s.mu.Unlock()
		return false, false
	}
	ch := make(chan permDecision, 1)
	s.perm = &permWait{req: req, reason: reason, ch: ch}
	// #46:权限等待超 2s 响一次铃(同一等待去重);落槌/打断即取消。
	// key 拷贝进闭包:AfterFunc 在自己的 goroutine 里跑,读 s.permBellKey
	// 会与 stopPermBell 的清零构成数据竞争(评审 P0);铃的标识在挂起
	// 那一刻就定死,不需要回读字段。
	if s.notify != nil {
		key := fmt.Sprintf("perm:%d", nextPermSeq())
		s.notify.ClearBell(key)
		s.permBellKey = key
		s.permBellTimer = time.AfterFunc(2*time.Second, func() {
			s.notify.Bell(key)
		})
	}
	s.parser.SetModal(true)
	modal := false
	if s.box != nil {
		s.box.SetPermissionScope(s.grantScopeOf(req), s.permScopeInDefault(req)) // #65:落槌前先说清「总是允许」批到哪
		modal = s.box.OpenPermission(req, reason)
	}
	s.mu.Unlock()
	if !modal {
		// 行模式(paperwhite/无框):退回文本三段式,按键仍由读循环
		// 的 modal 路由收,不抢 stdin。非 TTY 不会走到这里(main 仍走行通道)。
		target := req.Command
		if target == "" {
			target = req.RelPath
		}
		fmt.Fprintf(s.outLock(), "  [确认] 要执行: %s\n         原因: %s\n         允许吗? [y=一次/a=总是允许/N=拒绝] ", target, reason)
	}
	// #50:权限模态里选中「查看完整 diff」→ agent goroutine 在这里开全屏查看器
	// (reader goroutine 不能开 overlay,否则事件没人转发会死锁)。模态不落槌,
	// Esc 返回后重画,选中态 permSel 不变。
	for {
		select {
		case d := <-ch:
			return d.allow, d.always
		case r := <-s.diffViewReq:
			if s.diffViewer != nil {
				s.diffViewer(r)
			}
			if s.box != nil {
				s.box.RedrawPermission()
			}
		}
	}
}

// permViewReq 安全读取挂起问询的完整请求(#50):perm 字段受 s.mu 保护。
// 全量回传(含 Old/New 原文)——查看器要从原文重渲染,折叠 Diff 恢复不出行号。
func (s *lineSource) permViewReq() permission.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.perm == nil {
		return permission.Request{}
	}
	return s.perm.req
}

// grantScopeOf 「总是允许」在这条请求上的生效范围(档位取挂起那一刻的值)。
func (s *lineSource) grantScopeOf(req permission.Request) permission.GrantScope {
	return permission.GrantScopeOf(s.currentMode(), req)
}

// permScopeInDefault 模态按键「切档可写入配置」的提示只在该切的时候给:
// 当前是 default 档,且这次的「总是允许」切到别的档真能写入配置——撞上
// 危险黑名单的命令任何档位都恒问,劝人切档是白劝。请求由调用方传入:
// AskPermission 持着 s.mu 调用它,这里不能再进 permViewReq 取锁。
func (s *lineSource) permScopeInDefault(req permission.Request) bool {
	mode := s.currentMode()
	return mode == permission.ModeDefault && permission.GrantScopeOf(mode, req) != permission.GrantOnce
}

// currentMode 问询端看到的权限档位;没注入读取器时视为 default。
func (s *lineSource) currentMode() permission.Mode {
	if s.permMode == nil {
		return permission.ModeDefault
	}
	return s.permMode()
}

// stopPermBell #46:落槌/打断即取消挂起的权限等待铃,允许下次再响。
// 字段与 AskPermission 同锁:CancelPermission(finishPermission)在别的
// goroutine 里跑,裸读写 permBellKey/Timer 是数据竞争(评审 P0)。
// 两个调用方都在自身不持 mu 时进来,这里上锁不会自锁。
func (s *lineSource) stopPermBell() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.permBellTimer != nil {
		s.permBellTimer.Stop()
		s.permBellTimer = nil
	}
	if s.notify != nil && s.permBellKey != "" {
		s.notify.ClearBell(s.permBellKey)
		s.permBellKey = ""
	}
}

// CancelPermission 取消挂起的权限模态(默认拒绝)并封住本轮后续问询。
// 主循环收到 Ctrl-C/Esc 打断时调用:agent 阻塞在 AskPermission 上,
// 不取消就会让 <-done 永远等不到。
func (s *lineSource) CancelPermission() {
	s.stopPermBell() // #46
	s.mu.Lock()
	s.permAbort = true
	pw := s.perm
	s.perm = nil
	s.parser.SetModal(false)
	modal := s.box != nil && s.box.PermissionActive()
	if s.box != nil {
		s.box.ClosePermission()
	}
	s.mu.Unlock()
	if !modal && pw != nil {
		fmt.Fprintln(s.outLock()) // 文本三段式没有用户回显,补行分隔
	}
	if pw != nil {
		pw.ch <- permDecision{}
	}
}

// ResetPermissionAbort 新一轮开始前解封权限问询。
func (s *lineSource) ResetPermissionAbort() {
	s.mu.Lock()
	s.permAbort = false
	s.mu.Unlock()
}

// permissionPending 报告是否有挂起的权限模态。
func (s *lineSource) permissionPending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.perm != nil
}

// dispatchPermission 权限模态按键:↑↓ 选择、⏎ 确认、y/a/n 直按、Esc 拒绝。
// Shift+Tab 例外:放行给 pickMode,由主循环切门后重画模态(default 档的
// 提示行让人「Shift+Tab 切 work」,这里吞掉就会按不动)。
func (s *lineSource) dispatchPermission(e inputEvent) {
	if e.Kind == evShiftTab {
		s.pickMode()
		return
	}
	switch e.Kind {
	case evKey:
		switch strings.ToLower(e.Text) {
		case "y":
			s.finishPermission(true, false)
		case "a":
			s.finishPermission(true, true)
		case "n":
			s.finishPermission(false, false)
		}
	case evLine:
		if s.box != nil && s.box.PermissionActive() {
			// #50:选中「查看完整 diff」→ 把请求交给 agent goroutine 开全屏查看器,
			// 模态不落槌、permSel 不变(Esc 返回后选中态保留)。
			if _, _, view := s.box.PermissionPickEx(); view {
				select {
				case s.diffViewReq <- s.permViewReq():
				default:
				}
				return
			}
			if allow, always, ok := s.box.PermissionPick(); ok {
				s.finishPermission(allow, always)
			}
			return
		}
		s.finishPermission(true, false) // 文本模式:⏎ = 允许一次
	case evEsc:
		s.finishPermission(false, false)
	case evUp, evLeft:
		if s.box != nil {
			s.box.PermissionMove(-1)
		}
	case evDown, evRight:
		if s.box != nil {
			s.box.PermissionMove(1)
		}
	}
}

// finishPermission 落槌并唤醒阻塞的问询端。
func (s *lineSource) finishPermission(allow, always bool) {
	s.stopPermBell() // #46
	s.mu.Lock()
	pw := s.perm
	s.perm = nil
	s.parser.SetModal(false)
	modal := s.box != nil && s.box.PermissionActive()
	if s.box != nil {
		s.box.ClosePermission()
	}
	s.mu.Unlock()
	if !modal {
		fmt.Fprintln(s.outLock()) // 文本三段式:用户按键不回显,补行分隔
	}
	if pw != nil {
		pw.ch <- permDecision{allow: allow, always: always}
	}
}

// RefreshPermission 换档后按当前档位重画挂起的权限模态(模态开着时 Shift+Tab
// 经 dispatchPermission → pickMode → 主循环切门,再调这里);没有挂起问询则无事。
func (s *lineSource) RefreshPermission() {
	if !s.permissionPending() {
		return
	}
	if s.box != nil {
		req := s.permViewReq()
		s.box.SetPermissionScope(s.grantScopeOf(req), s.permScopeInDefault(req)) // 换档后范围跟着变
		s.box.RedrawPermission()
	}
}

// setPermMode 注入档位读取器(askDecision 构造时调一次;之后只读)。
func (s *lineSource) setPermMode(fn func() permission.Mode) { s.permMode = fn }

// say 打一行系统提示(问询端的一次性告知)。固定布局下经 transcript 落在
// 正文流里(记账 + 锚定):以前顺着光标写,而落槌后光标停在输入框内,这行
// 「只在本会话生效」写进了输入行,下一次框重画就没了(#65)。line-mode 保持
// 直写屏幕的历史行为。
func (s *lineSource) say(msg string) {
	if w := s.box.transcriptOut(); w != nil {
		fmt.Fprintln(w, statusTheme.RenderWhisper("  "+msg))
		return
	}
	fmt.Fprintf(s.outLock(), "  %s\n", msg)
}

// lateGateMode 给问询端一个「调用时才读门」的档位读取器。门在问询端之后才
// 构造,所以传的是门的指针的指针。#65 修掉的坑:这里以前写 gate.Mode(方法
// 值),方法值在创建那一刻就把(nil 的)接收者存了下来,问询端从此永远读到
// default 档——work/yolo 下按 a 也打「只在本会话生效」,模态上的授权范围
// 一律标成本会话。
func lateGateMode(gate **permission.Gate) func() permission.Mode {
	return func() permission.Mode { return (*gate).Mode() }
}

// askDecision 权限问询端构造(REPL 主门与 task 子代理共用):TTY 走行源的
// 模态问询(按键不进编辑缓冲);非 TTY(管道/评测)从行通道读一行 y/a,
// EOF 与其余输入 = 拒绝,fail-safe。拆自 repl.go。
// mode 报告落槌那一刻的权限档位(nil = 视为非 default)。default 档下
// [permissions].allow_commands 不参与决策(#14 钉死逐问),且 Gate 在这档
// 不持久化授权——「a 总是允许」只落会话 grant(同一条命令本会话内免问),
// 不写项目配置。这里打一行提示把范围说清,并指路:要写进配置请切 work 档
// (Shift+Tab 或 --mode work)。其它三档 a 照旧,不打提示。
func askDecision(src *lineSource, lines <-chan string, mode func() permission.Mode) func(permission.Request, string) (bool, bool) {
	src.setPermMode(mode) // 模态提示也要知道档位(每次开模态前读取,跟随 Shift+Tab 热切)
	inDefault := func() bool { return mode == nil || mode() == permission.ModeDefault }
	return func(req permission.Request, reason string) (bool, bool) {
		if src.IsTTY() {
			obs := src.permObs // #65:工具行跟着问询换状态(等你确认 → 获批后执行)
			if obs != nil {
				obs.PermissionAsked(req)
			}
			allow, always := src.AskPermission(req, reason)
			if obs != nil {
				obs.PermissionResolved(allow)
			}
			if allow && always && inDefault() {
				// 固定布局下这行进正文流(#65),控制在一行内(80 列)免得折行。
				src.say("[提示] default 档「总是允许」只在本会话生效,不写入配置;要写入请切 work 档")
			}
			return allow, always
		}
		l, ok := <-lines
		if !ok {
			return false, false
		}
		switch strings.ToLower(strings.TrimSpace(l)) {
		case "y":
			return true, false // 一次
		case "a":
			// 非 TTY 没有模态可提示,提示文案走 stderr:评测/管道的 stdout 契约不变。
			if inDefault() {
				fmt.Fprintln(os.Stderr, "[提示] default 档「总是允许」只在本会话生效,不写入配置(要写入配置请 --mode work)。")
			}
			return true, true // 总是:work 档命令规则落项目配置;default 档与文件批准仅本会话
		default:
			return false, false
		}
	}
}
