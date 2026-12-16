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
	asker  permAsker // 发起这次问询的门:范围标注按它算,换档重画时也读它
	ch     chan permDecision
}

// permAsker 是「负责这次问询的那扇门」在问询端眼里的样子。#65:REPL 主门与
// task 子门共用一个问询端,而 Shift+Tab 只切主门,子门停在启动档位,两扇门的
// 档位会不同。落授权的永远是发起问询的门(Gate.grant 按它自己的档位决定
// 写不写配置),所以「总是允许」的范围标注与事后说明也必须读它:读主门的话,
// 两门档位不一致时模态会对「a 是否写入配置」给出与事实相反的承诺。
type permAsker struct {
	mode func() permission.Mode // 发起问询的门的档位(调用时读,跟随换档);nil = 视为 default
	// switchable:Shift+Tab 切得到这扇门。只有主门为真——子门的档位在派生时
	// 定死,劝人「切档可写入配置」是白劝。
	switchable bool
}

// inDefault 发起问询的门当前是不是 default 档。
func (a permAsker) inDefault() bool {
	return a.mode == nil || a.mode() == permission.ModeDefault
}

// grantScope 「总是允许」在这条请求上的生效范围。
func (a permAsker) grantScope(req permission.Request) permission.GrantScope {
	mode := permission.ModeDefault
	if a.mode != nil {
		mode = a.mode()
	}
	return permission.GrantScopeOf(mode, req)
}

// adviseSwitch 模态按键「切档可写入配置」的提示只在该切的时候给:Shift+Tab
// 切得到这扇门,当前是 default 档,且这次的「总是允许」切到别的档真能写入
// 配置——撞上危险黑名单的命令任何档位都恒问,劝人切档是白劝。
func (a permAsker) adviseSwitch(req permission.Request) bool {
	return a.switchable && a.inDefault() && a.grantScope(req) != permission.GrantOnce
}

// AskPermission 在 alt-screen 里弹权限模态并阻塞等落槌(v3)。
// 由 agent/task goroutine 调用;按键由读循环 dispatch 直接喂给模态,
// 不经过主循环(主循环此时正等 Run 完成)。这是 REPL 主门的入口(范围按主门
// 档位标注);别的门经 askDecisionFor 来,带上自己的档位。
func (s *lineSource) AskPermission(req permission.Request, reason string) (bool, bool) {
	return s.askPermission(permAsker{mode: s.currentMode, switchable: true}, req, reason)
}

// askPermission AskPermission 的通用形:a 是发起这次问询的门。
// permAskMu 将并发子代理的问询串行排队(同一时刻只开一个模态);CancelPermission
// 不拿此锁,因此 Esc/Ctrl-C 打断当前模态后排队者复核 permAbort 即立刻退出,永不死锁。
func (s *lineSource) askPermission(a permAsker, req permission.Request, reason string) (bool, bool) {
	s.permAskMu.Lock()
	defer s.permAskMu.Unlock()
	s.mu.Lock()
	if s.permAbort { // 本轮已打断:不再弹第二次
		s.mu.Unlock()
		return false, false
	}
	ch := make(chan permDecision, 1)
	s.perm = &permWait{req: req, reason: reason, asker: a, ch: ch}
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
		s.box.SetPermissionScope(a.grantScope(req), a.adviseSwitch(req)) // #65:落槌前先说清「总是允许」批到哪
		modal = s.box.OpenPermission(req, reason)
	}
	s.mu.Unlock()
	if !modal {
		// 行模式(如无框主题):退回文本三段式,按键仍由读循环
		// 的 modal 路由收,不抢 stdin。非 TTY 不会走到这里(main 仍走行通道)。
		fmt.Fprint(s.outLock(), permPromptText(req, reason))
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

// permAsking 安全读取挂起问询的门与请求(perm 字段受 s.mu 保护):换档后重画
// 模态,范围仍按发起这次问询的那扇门算,不回头读主门。
func (s *lineSource) permAsking() (permAsker, permission.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.perm == nil {
		return permAsker{}, permission.Request{}
	}
	return s.perm.asker, s.perm.req
}

// currentMode 主门的权限档位(问询端注入的读取器);没注入时视为 default。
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
// 主门的问询范围跟着新档位变;子门的问询(Shift+Tab 切不到它)重画后范围不变。
func (s *lineSource) RefreshPermission() {
	if !s.permissionPending() {
		return
	}
	if s.box != nil {
		asker, req := s.permAsking()
		s.box.SetPermissionScope(asker.grantScope(req), asker.adviseSwitch(req)) // 换档后范围跟着变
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

// askDecision 权限问询端构造(REPL 主门用;task 子门走 askDecisionFor,同一条
// 问询流水):TTY 走行源的模态问询(按键不进编辑缓冲);非 TTY(管道/评测)从
// 行通道读一行 y/a,EOF 与其余输入 = 拒绝,fail-safe。拆自 repl.go。
// mode 报告落槌那一刻的权限档位(nil = 视为 default)。default 档下
// [permissions].allow_commands 不参与决策(#14 钉死逐问),且 Gate 在这档
// 不持久化授权——「a 总是允许」只落会话 grant(同一条命令本会话内免问),
// 不写项目配置。这里打一行提示把范围说清,并指路:要写进配置请切 work 档
// (Shift+Tab 或 --mode work)。其它三档 a 照旧,不打提示。
func askDecision(src *lineSource, lines <-chan string, mode func() permission.Mode) func(permission.Request, string) (bool, bool) {
	src.setPermMode(mode) // 模态提示也要知道档位(每次开模态前读取,跟随 Shift+Tab 热切)
	return askAs(src, lines, permAsker{mode: mode, switchable: true})
}

// askDecisionFor 给另一扇门造问询端(#65:task 子门)。行源、行通道、按键与
// askDecision 完全相同,只是「说话的门」不同:模态的范围标注、换档重画、按 a
// 之后的事后说明都读这扇门自己的档位——落授权的正是它,标注才不会与落槌
// 相反。Shift+Tab 切不到这扇门,模态也就不劝「切档可写入配置」。
func askDecisionFor(src *lineSource, lines <-chan string, mode func() permission.Mode) func(permission.Request, string) (bool, bool) {
	return askAs(src, lines, permAsker{mode: mode, switchable: false})
}

func askAs(src *lineSource, lines <-chan string, a permAsker) func(permission.Request, string) (bool, bool) {
	return func(req permission.Request, reason string) (bool, bool) {
		if src.IsTTY() {
			obs := src.permObs // #65:工具行跟着问询换状态(等你确认 → 获批后执行)
			if obs != nil {
				obs.PermissionAsked(req)
			}
			allow, always := src.askPermission(a, req, reason)
			if obs != nil {
				obs.PermissionResolved(allow)
			}
			if allow && always {
				if note := a.alwaysNote(req); note != "" {
					src.say(note)
				}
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
			// 子门的档位就是启动档位,「--mode work」的指路对它同样成立。
			if a.inDefault() {
				fmt.Fprintln(os.Stderr, "[提示] default 档「总是允许」只在本会话生效,不写入配置(要写入配置请 --mode work)。")
			}
			return true, true // 总是:work 档命令规则落项目配置;default 档与文件批准仅本会话
		default:
			return false, false
		}
	}
}

// alwaysNote 按 a 之后的一句说明,只在 default 档需要(这档不写配置),其余
// 返回空串。主门指路切 work 档;子门切不到,只说明它按启动档位问询、授权
// 也只留在这一次子代理里(子门随子代理销毁)。文案控制在一行内(80 列):
// 固定布局下这行进正文流(#65),折行会多占一行。
func (a permAsker) alwaysNote(req permission.Request) string {
	if !a.inDefault() {
		return ""
	}
	if a.switchable {
		return "[提示] default 档「总是允许」只在本会话生效,不写入配置;要写入请切 work 档"
	}
	if a.grantScope(req) != permission.GrantSession {
		return "" // 危险黑名单恒问:模态已标「仅此一次」,没有范围可说明
	}
	return "[提示] 子代理(启动档位 default):「总是允许」只对本次子代理生效,不写入配置"
}
