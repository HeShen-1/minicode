// REPL 行源(#24):把 stdin 变成「行 + 换档键」两个通道。
//
//   - TTY:cbreak 模式逐字节读,经 inputParser 还原成事件(Shift+Tab /
//     bracketed paste / 退格),自己回显。没有这一层,Shift+Tab(\x1b[Z)和
//     多行粘贴在 cooked 模式下根本到不了进程。
//   - 非 TTY(管道/评测/测试):逐行 Scanner,行为与 #24 之前逐字节一致——
//     非交互路径零 TTY 假设。TTY 判定就是 termios ioctl 本身(成功即终端)。
//
// 结构不变量(#14 验收):REPL 保留自有 select 循环——信号/行源/confirm
// 全是通道消费,这里只换行源内部实现,不引入 bubbletea。
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/charmbracelet/x/term"
)

// lineSource 是 REPL 的行源。lines 语义同旧 Scanner 行通道(权限问询的
// y/a/N 也走它);modeKeys 是 Shift+Tab 信号(容量 1,忙时合并不阻塞解析)。
type lineSource struct {
	in       *os.File
	out      io.Writer
	lines    chan string
	modeKeys chan struct{}
	picks    chan string     // 候选子框的选中值(/resume,#33)
	overlay  chan inputEvent // 全屏查看器事件通道(#33);nil=关闭,非 nil 时 dispatch 全量转发
	restore  func()          // TTY 时还原 termios;非 TTY(或 cbreak 失败)为 nil → Scanner 路径
	box      *inputBox       // TTY 且主题带框时的输入框渲染器(#31);nil = 传统行回显

	mu       sync.Mutex   // 保护 parser:读循环与 Current() 并发访问
	escTimer *time.Timer  // 孤立 ESC 判定器(30ms;fd deadline 对 TTY 不可靠)
	parser   *inputParser // TTY 路径的字节→事件状态机(含编辑缓冲)
}

// newLineSource 造行源并探测终端:termios 可读可写才进 cbreak。
func newLineSource(in *os.File, out io.Writer) *lineSource {
	src := &lineSource{
		in:       in,
		out:      out,
		lines:    make(chan string),
		modeKeys: make(chan struct{}, 1),
		picks:    make(chan string, 1),
		parser:   newInputParser(),
	}
	src.restore = enableCbreak(in.Fd()) // nil = 非 TTY 或 ioctl 失败 → Scanner 路径
	return src
}

// Lines 提交行通道(与旧 Scanner 行通道同义)。
func (s *lineSource) Lines() <-chan string { return s.lines }

// IsTTY 报告行源是否在真终端上(cbreak 探测成功即终端):
// TTY 专属铬件(吉祥物横幅、边框输入框)据此决定是否上场;
// 管道/评测/测试恒 false,零 TTY 假设不变。
func (s *lineSource) IsTTY() bool { return s.restore != nil }

// EnableBox 装配边框输入框(#31):REPL 在 TTY 且主题 InputFrame 非 none 时调用。
func (s *lineSource) EnableBox(b *inputBox) { s.box = b }

// UseBox 报告是否走边框输入框形态(等待输入态画框,提交收框)。
func (s *lineSource) UseBox() bool { return s.box != nil }

// ReDrawCurrent 用当前缓冲重画框(effort 动效 ticker 用,#33);框不在场 no-op。
func (s *lineSource) ReDrawCurrent() {
	s.mu.Lock()
	buf := string(s.parser.runes)
	s.mu.Unlock()
	if s.box != nil {
		s.box.Redraw(buf)
	}
}

// OverlayActive 报告查看器路由是否在场(读锁语义;dispatch 单线程调用)。
func (s *lineSource) OverlayActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.overlay != nil
}

// Height 终端高探测(#33 菜单/子框窗口预算):失败给 24。
func (s *lineSource) Height() int {
	if _, h, err := term.GetSize(s.in.Fd()); err == nil && h > 0 {
		return h
	}
	return 24
}

// Width 终端宽探测:失败给 80(框宽的保守兜底)。
func (s *lineSource) Width() int {
	if w, _, err := term.GetSize(s.in.Fd()); err == nil && w > 0 {
		return w
	}
	return 80
}

// DrawPromptBox 等待输入态的入场画:主 goroutine 在循环顶调用,
// 把当前主题快照与编辑缓冲交给输入框(主题热切在下一个循环顶生效)。
func (s *lineSource) DrawPromptBox() {
	if s.box == nil {
		return
	}
	s.mu.Lock()
	buf := string(s.parser.runes)
	s.mu.Unlock()
	s.box.DrawPrompt(statusTheme, buf)
}

// ClearBox 把屏上的输入框整框抹掉(Ctrl-C 等信号退场路径;Ctrl-D 的清框
// 已在 dispatch 的 evEOF 分支做过)。无框 = no-op。
func (s *lineSource) ClearBox() {
	if s.box != nil {
		s.box.Clear()
	}
}

// BeginOverlay 进入全屏查看器(#33):dispatch 把事件全量转发到返回的通道,
// 框/行通道暂停;EndOverlay 复位(清缓冲,防查看器期间的按键漏进编辑)。
func (s *lineSource) BeginOverlay() <-chan inputEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := make(chan inputEvent, 64)
	s.overlay = ch
	return ch
}

// EndOverlay 退出查看器:关路由、清缓冲。
func (s *lineSource) EndOverlay() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.overlay = nil
	s.parser.runes = s.parser.runes[:0]
}

// Picks 候选子框选中值通道(容量 1;Esc 取消则不投递)。
func (s *lineSource) Picks() <-chan string { return s.picks }

// ModeKeys Shift+Tab 换档信号通道。
func (s *lineSource) ModeKeys() <-chan struct{} { return s.modeKeys }

// Restore 还原终端状态。REPL 每条退出路径都必须调它:cbreak 不还原,
// 等于把无回显的终端留给用户 shell。
func (s *lineSource) Restore() {
	if s.restore != nil {
		s.restore()
		s.restore = nil
	}
}

// run 是读循环(独立 goroutine,主循环才能同时 select 信号)。
func (s *lineSource) run() {
	defer close(s.lines)
	if s.restore == nil {
		s.runScanner()
		return
	}
	s.runTTY()
}

// runScanner 非 TTY 路径:逐行透传,EOF 关通道——与 #24 之前的 Scanner 循环一致。
func (s *lineSource) runScanner() {
	sc := bufio.NewScanner(s.in)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		s.lines <- sc.Text()
	}
}

// runTTY TTY 路径:逐块读字节 → 解析 → 派发。EOF/错误关通道退出;
// 卡在 lines 发送上的预打字输入,与旧实现一样等主循环来收(背压不变)。
func (s *lineSource) runTTY() {
	defer s.Restore()
	buf := make([]byte, 256)
	for {
		n, err := s.in.Read(buf)
		if n > 0 {
			evs := s.feedBytes(buf[:n]) // 加锁喂入,孤立 ESC 起 30ms 判定
			if s.dispatch(evs) {
				return // Ctrl-D 空行:输入流结束
			}
		}
		if err != nil {
			return
		}
	}
}

// Current 当前编辑缓冲:Shift+Tab 重绘提示行时不丢用户已敲的字(含粘贴的多行)。
// 与解析互斥——parser 归读循环写,REPL 主循环跨 goroutine 读。
func (s *lineSource) Current() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.parser.runes)
}

// dispatch 派发解析事件:框在场时 echo/erase 走整框重画、提交先收框再进行
// 通道;框不在场(非 TTY / 主题 none / agent 干活期间预打字)保持旧行回显,
// 逐字节不变。返回 true = 输入流结束(evEOF,先清框再退)。
func (s *lineSource) dispatch(evs []inputEvent) bool {
	if s.OverlayActive() { // 查看器在场(#33):事件全量转发,编辑/框/行通道暂停
		for _, e := range evs {
			select {
			case s.overlay <- e:
			default: // 查看器卡住:丢事件不堵读循环
			}
		}
		return false
	}
	for _, e := range evs {
		switch e.Kind {
		case evEcho, evErase:
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf := string(s.parser.runes)
				s.mu.Unlock()
				s.box.CloseGauge()  // 开始打字即收数轴(#33)
				s.box.ClosePicker() // 开始打字即收子框(#33)
				s.box.ReopenMenu()  // 输入变化重开菜单(Esc 收起后,再敲键重现)
				s.box.Live(buf)     // 回看中一打字就回到实时
				s.box.Redraw(buf)
			} else {
				fmt.Fprint(s.out, e.Text)
			}
		case evLine:
			if s.box != nil && s.box.IsActive() && s.box.GaugeActive() { // 数轴优先(#33)
				if v, ok := s.box.GaugePick(); ok {
					s.mu.Lock()
					s.parser.runes = nil
					s.mu.Unlock()
					s.box.CollapseQuiet() // 已回显过命令名,选档不再打第二行
					select {
					case s.picks <- v:
					default:
					}
					continue
				}
			}
			if s.box != nil && s.box.IsActive() && s.box.PickerActive() {
				if v, ok := s.box.PickerPick(); ok {
					s.mu.Lock()
					s.parser.runes = nil // 缓冲里的 "/resume" 一并清掉
					s.mu.Unlock()
					s.box.CollapseQuiet() // 已回显过命令名,选候选不再打第二行
					select {
					case s.picks <- v:
					default: // 已有未取值:丢弃,主循环稍后自会消费
					}
					continue
				}
			}
			text := e.Text
			if s.box != nil && s.box.IsActive() {
				if name, ok := s.box.TakeSelected(e.Text); ok {
					text = name
				}
				s.box.Collapse(text)
			}
			s.lines <- text
		case evPageUp, evPageDown:
			// 对话回看:PageUp 上翻 / PageDown 下翻;无框(非 TTY/矮屏)忽略。
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf := string(s.parser.runes)
				s.mu.Unlock()
				delta := 1
				if e.Kind == evPageUp {
					delta = -1
				}
				s.box.Scroll(delta, buf)
			}
		case evShiftTab:
			select {
			case s.modeKeys <- struct{}{}:
			default: // 已有未消费信号:合并,解析不停摆
			}
		case evUp, evDown, evLeft, evRight: // 数轴 > 子框 > 菜单(#33;←→ 只给数轴)
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf := string(s.parser.runes)
				s.mu.Unlock()
				d := 1
				if e.Kind == evUp || e.Kind == evLeft {
					d = -1
				}
				if s.box.GaugeActive() {
					s.box.GaugeMove(d)
					s.box.Redraw(buf)
					continue
				}
				if e.Kind == evLeft || e.Kind == evRight {
					continue // 非数轴态的 ←→ 不做菜单导航
				}
				switch {
				case s.box.PickerActive():
					d := 1
					if e.Kind == evUp {
						d = -1
					}
					s.box.PickerMove(d)
					s.box.Redraw(buf)
				case s.box.MenuOpen(buf):
					d := 1
					if e.Kind == evUp {
						d = -1
					}
					s.box.MoveSel(buf, d)
					s.box.Redraw(buf)
				}
			}
		case evEsc: // 数轴取消 > 子框取消 > 收起菜单(#33)
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf := string(s.parser.runes)
				s.mu.Unlock()
				switch {
				case s.box.GaugeActive():
					s.box.CloseGauge()
					s.box.Redraw(buf)
				case s.box.PickerActive():
					s.box.ClosePicker()
					s.box.Redraw(buf)
				case s.box.MenuOpen(buf):
					s.box.CloseMenu()
					s.box.Redraw(buf)
				}
			}
		case evTab: // 斜杠补全(#31 实机反馈):就地改缓冲并整框重画;
			// 不在命令上下文时是 no-op——制表符永远不进缓冲。
			// 公共前缀=已敲内容时,继续 Tab 在候选间循环到全名(#33 实机反馈)。
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf := string(s.parser.runes)
				if comp, ok := completeSlash(buf); ok {
					s.parser.runes = []rune(comp)
					buf = comp
				} else if s.box.MenuOpen(buf) {
					if name, ok := s.box.CycleSel(buf); ok {
						s.parser.runes = []rune(name)
						buf = name
					}
				}
				s.mu.Unlock()
				s.box.Redraw(buf)
			}
		case evEOF:
			if s.box != nil {
				s.box.Clear()
			}
			return true
		}
	}
	return false
}

// feedBytes 喂字节给 parser(与 Current() 互斥)并返回事件;喂出孤立 ESC
// 就起 30ms 判定器——期间来了后续字节,序列被消费,判定自然落空。
// 不用 fd SetReadDeadline:实测对部分 TTY 不生效,会把读循环挂死。
func (s *lineSource) feedBytes(b []byte) []inputEvent {
	s.mu.Lock()
	evs := s.parser.feed(b)
	armed := s.parser.EscArmed()
	if armed && s.escTimer == nil {
		s.escTimer = time.AfterFunc(30*time.Millisecond, s.fireEsc)
	}
	s.mu.Unlock()
	return evs
}

// fireEsc 孤立 ESC 判定到点:仍孤立才消费出 evEsc(锁内复核)。
func (s *lineSource) fireEsc() {
	s.mu.Lock()
	s.escTimer = nil
	if !s.parser.EscArmed() {
		s.mu.Unlock()
		return
	}
	ev := s.parser.TakeEsc()
	s.mu.Unlock()
	if ev != nil {
		s.dispatch([]inputEvent{*ev})
	}
}
