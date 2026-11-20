// REPL 行源(#24 / v3 编辑器):把 stdin 变成「行 + 换档键 + 中断 + 权限决策」通道。
//
//   - TTY:cbreak 模式逐字节读,经 inputParser 还原成事件(Shift+Tab /
//     bracketed paste / 编辑键 / 历史搜索 / 权限模态),自己回显。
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
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/HeShen-1/minicode/internal/permission"
)

// permDecision 是权限模态的一次落槌。
type permDecision struct {
	allow  bool
	always bool
}

// permWait 是一次挂起的权限问询:问询端阻塞等 ch,读循环收到按键后落槌。
type permWait struct {
	req    permission.Request
	reason string
	ch     chan permDecision
}

// lineSource 是 REPL 的行源。lines 语义同旧 Scanner 行通道(权限问询的
// y/a/N 也走它);modeKeys 是 Shift+Tab 信号(容量 1,忙时合并不阻塞解析)。
type lineSource struct {
	in         *os.File
	out        io.Writer
	lines      chan string
	modeKeys   chan struct{}
	picks      chan string       // 候选子框的选中值(/resume,#33)
	overlay    chan inputEvent   // 全屏查看器事件通道(#33);nil=关闭,非 nil 时 dispatch 全量转发
	interrupts chan struct{}     // 干活中 Esc 打断(v3);容量 1,合并
	restore    func()            // TTY 时还原 termios;非 TTY(或 cbreak 失败)为 nil → Scanner 路径
	proto      *terminalProtocol // TTY 时开启/关闭 bracketed paste 与增强键盘协议(#36)
	box        *inputBox         // TTY 且主题带框时的输入框渲染器(#31);nil = 传统行回显

	history   *promptHistory // 提示历史(v3);非 TTY 也保留内存态
	histIdx   int            // 历史浏览位置:len = 草稿
	histDraft string         // 进入历史前保存的草稿

	searchOrig string // Ctrl-R 开始前的草稿
	searchPos  int    // 当前匹配在历史中的下标

	perm      *permWait // 挂起的权限模态(v3)
	permAbort bool      // 本轮已取消:后续 Ask 直接拒绝,不再弹窗

	running bool // agent 正在跑:Esc 才具有「打断」语义(v3)

	toolToggle func() // Ctrl-O 展开/收起最近工具输出(v3)

	mu       sync.Mutex   // 保护 parser:读循环与 Current() 并发访问
	outMu    sync.Mutex   // 权限文本三段式的写串行(问询端 vs 读循环,#38)
	escTimer *time.Timer  // 孤立 ESC 判定器(30ms;fd deadline 对 TTY 不可靠)
	parser   *inputParser // TTY 路径的字节→事件状态机(含编辑缓冲)
}

// newLineSource 造行源并探测终端:termios 可读可写才进 cbreak。
func newLineSource(in *os.File, out io.Writer) *lineSource {
	src := &lineSource{
		in:         in,
		out:        out,
		lines:      make(chan string),
		modeKeys:   make(chan struct{}, 1),
		picks:      make(chan string, 1),
		interrupts: make(chan struct{}, 1),
		history:    newPromptHistory(),
		parser:     newInputParser(),
	}
	src.restore = enableCbreak(in.Fd()) // nil = 非 TTY 或 ioctl 失败 → Scanner 路径
	if src.restore != nil {             // 历史只服务交互路径:评测/管道不碰用户 home
		src.proto = newTerminalProtocol(out)
		src.proto.Enable() // 开启 paste/键盘协议;非 TTY 一行序列都不写(#36)
		src.history.load()
	}
	src.histIdx = src.history.len()
	return src
}

// Lines 提交行通道(与旧 Scanner 行通道同义)。
func (s *lineSource) Lines() <-chan string { return s.lines }

// Interrupts 干活中 Esc 打断通道(v3);主循环在 agent 运行 select 里消费。
func (s *lineSource) Interrupts() <-chan struct{} { return s.interrupts }

// IsRunning 报告 agent 是否正在干活(#38):预打字据此走输入框草稿区而非 transcript。
func (s *lineSource) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// SetToolToggle 挂 Ctrl-O 回调(展开/收起最近工具输出)。
func (s *lineSource) SetToolToggle(fn func()) { s.toolToggle = fn }

// SetRunning 标记 agent 是否在干活:Esc 只有运行时才升格为「打断」,
// 避免空闲时按 Esc 在通道里留一枚陈旧信号、下一轮一开跑就被打断。
// 进入运行态先清掉陈旧信号。
func (s *lineSource) SetRunning(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = v
	if v {
		select {
		case <-s.interrupts:
		default:
		}
	}
}

// IsTTY 报告行源是否在真终端上(cbreak 探测成功即终端):
// TTY 专属铬件(吉祥物横幅、边框输入框)据此决定是否上场;
// 管道/评测/测试恒 false,零 TTY 假设不变。
func (s *lineSource) IsTTY() bool { return s.restore != nil }

// EnableBox 装配边框输入框(#31):REPL 在 TTY 且主题 InputFrame 非 none 时调用。
// 同时打开富编辑(光标/软换行/历史),行模式保持旧语义。
func (s *lineSource) EnableBox(b *inputBox) {
	s.box = b
	s.mu.Lock()
	s.parser.SetRich(true)
	s.mu.Unlock()
}

// UseBox 报告是否走边框输入框形态(等待输入态画框,提交收框)。
func (s *lineSource) UseBox() bool { return s.box != nil }

// ReDrawCurrent 用当前缓冲重画框(effort 动效 ticker / 工具展开用,#33);
// 框不在场 no-op。
func (s *lineSource) ReDrawCurrent() {
	s.mu.Lock()
	buf, cur := s.parser.Text(), s.parser.Cursor()
	s.mu.Unlock()
	if s.box != nil {
		s.box.Redraw(buf, cur)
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
	buf, cur := s.parser.Text(), s.parser.Cursor()
	s.mu.Unlock()
	s.box.DrawPrompt(statusTheme, buf, cur)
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
	s.parser.ClearBuffer()
}

// Picks 候选子框选中值通道(容量 1;Esc 取消则不投递)。
func (s *lineSource) Picks() <-chan string { return s.picks }

// ModeKeys Shift+Tab 换档信号通道。
func (s *lineSource) ModeKeys() <-chan struct{} { return s.modeKeys }

// outLock 权限文本三段式的写出口:问询端(agent goroutine)与落槌端(读
// 循环)会并发写同一个 out。生产 out 是 screenWriter 自带锁;这里再串行一次,
// 让注入裸 buffer 的测试在 -race 下也干净(#38)。
func (s *lineSource) outLock() io.Writer {
	s.outMu.Lock()
	return lockedWriter{s}
}

// lockedWriter 与 outLock 配对:Write 返回时释放锁。
type lockedWriter struct{ s *lineSource }

func (w lockedWriter) Write(p []byte) (int, error) {
	n, err := w.s.out.Write(p)
	w.s.outMu.Unlock()
	return n, err
}

// Restore 还原终端状态。REPL 每条退出路径都必须调它:cbreak 不还原,
// 等于把无回显的终端留给用户 shell。
func (s *lineSource) Restore() {
	if s.proto != nil { // 关 paste/键盘协议(幂等:重复 Restore 只发一次关闭)
		s.proto.Disable()
	}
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
	return s.parser.Text()
}

// CurrentCursor 当前光标(rune 下标);与 Current 同锁。
func (s *lineSource) CurrentCursor() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parser.Cursor()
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
	s.parser.SetModal(true)
	modal := false
	if s.box != nil {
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
	d := <-ch
	return d.allow, d.always
}

// CancelPermission 取消挂起的权限模态(默认拒绝)并封住本轮后续问询。
// 主循环收到 Ctrl-C/Esc 打断时调用:agent 阻塞在 AskPermission 上,
// 不取消就会让 <-done 永远等不到。
func (s *lineSource) CancelPermission() {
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
		if s.permissionPending() { // 权限模态独占键盘(v3)
			s.dispatchPermission(e)
			continue
		}
		switch e.Kind {
		case evEcho, evErase:
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf, cur := s.parser.Text(), s.parser.Cursor()
				s.mu.Unlock()
				s.box.CloseGauge()   // 开始打字即收数轴(#33)
				s.box.ClosePicker()  // 开始打字即收子框(#33)
				s.box.ReopenMenu()   // 输入变化重开菜单(Esc 收起后,再敲键重现)
				s.box.Live(buf, cur) // 回看中一打字就回到实时
				s.box.Redraw(buf, cur)
			} else if s.IsRunning() && s.box != nil {
				// agent 干活期间的预打字(#38):显示在输入框草稿区,不进 transcript。
				s.mu.Lock()
				buf, cur := s.parser.Text(), s.parser.Cursor()
				s.mu.Unlock()
				if !s.box.Draft(buf, cur) {
					fmt.Fprint(s.out, e.Text) // 矮屏 line-mode:Draft 没画,退回逐字回显
				}
			} else {
				fmt.Fprint(s.out, e.Text)
			}
		case evLine:
			if s.box != nil && s.box.IsActive() && s.box.GaugeActive() { // 数轴优先(#33)
				if v, ok := s.box.GaugePick(); ok {
					s.mu.Lock()
					s.parser.ClearBuffer()
					s.mu.Unlock()
					s.box.CollapseQuiet() // 已回显过命令名,选档不再打第二行
					s.pick(v)
					continue
				}
			}
			if s.box != nil && s.box.IsActive() && s.box.PickerActive() {
				if v, ok := s.box.PickerPick(); ok {
					s.mu.Lock()
					s.parser.ClearBuffer() // 缓冲里的 "/resume" 一并清掉
					s.mu.Unlock()
					s.box.CollapseQuiet() // 已回显过命令名,选候选不再打第二行
					s.pick(v)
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
			s.history.add(text)
			s.histIdx = s.history.len()
			s.histDraft = ""
			s.lines <- text
		case evPageUp, evPageDown:
			// 对话回看:PageUp 上翻 / PageDown 下翻;无框(非 TTY/矮屏)忽略。
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf, cur := s.parser.Text(), s.parser.Cursor()
				s.mu.Unlock()
				delta := 1
				if e.Kind == evPageUp {
					delta = -1
				}
				s.box.Scroll(delta, buf, cur)
			}
		case evShiftTab:
			s.pickMode()
		case evUp, evDown, evLeft, evRight: // 数轴 > 子框 > 菜单 > 光标/历史(v3)
			s.dispatchArrow(e.Kind)
		case evHome:
			s.dispatchHomeEnd(true)
		case evEnd:
			s.dispatchHomeEnd(false)
		case evDelete:
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				changed := s.parser.buf.Delete()
				buf, cur := s.parser.Text(), s.parser.Cursor()
				s.mu.Unlock()
				if changed {
					s.box.Redraw(buf, cur)
				}
			}

		case evChanged, evMove:
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf, cur := s.parser.Text(), s.parser.Cursor()
				s.mu.Unlock()
				s.box.Redraw(buf, cur)
			} else if s.IsRunning() && s.box != nil {
				s.mu.Lock()
				buf, cur := s.parser.Text(), s.parser.Cursor()
				s.mu.Unlock()
				s.box.Draft(buf, cur)
			}
		case evCtrlO:
			if s.toolToggle != nil {
				s.toolToggle()
				// 展开/收起会重画 transcript 并把光标留在滚动区;输入框在场时
				// 要把光标还给打字点,否则接着敲字看不见光标。
				if s.box != nil && s.box.IsActive() {
					s.mu.Lock()
					buf, cur := s.parser.Text(), s.parser.Cursor()
					s.mu.Unlock()
					s.box.Redraw(buf, cur)
				}
			}
		case evCtrlR:
			if s.box != nil && s.box.IsActive() {
				s.startSearch()
			}
		case evSearchQuery:
			s.searchRefresh(e.Text, false)
		case evSearchNext:
			s.searchRefresh(s.currentQuery(), true)
		case evSearchAccept:
			s.finishSearch(false)
		case evSearchCancel:
			s.finishSearch(true)
		case evEsc: // 数轴取消 > 子框取消 > 收起菜单 > 清草稿 > 打断(v3)
			s.dispatchEsc()
		case evTab: // 斜杠补全(#31 实机反馈):就地改缓冲并整框重画;
			// 不在命令上下文时是 no-op——制表符永远不进缓冲。
			// 公共前缀=已敲内容时,继续 Tab 在候选间循环到全名(#33 实机反馈)。
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf := s.parser.Text()
				if comp, ok := completeSlash(buf); ok {
					s.parser.SetText(comp, -1)
					buf = comp
				} else if s.box.MenuOpen(buf) {
					if name, ok := s.box.CycleSel(buf); ok {
						s.parser.SetText(name, -1)
						buf = name
					}
				}
				cur := s.parser.Cursor()
				s.mu.Unlock()
				s.box.Redraw(buf, cur)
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

// pick 投递子框/数轴选中值(容量 1,已有未取值则丢弃)。
func (s *lineSource) pick(v string) {
	select {
	case s.picks <- v:
	default:
	}
}

// pickMode Shift+Tab 换档信号:容量 1,已有未消费信号则合并。
func (s *lineSource) pickMode() {
	select {
	case s.modeKeys <- struct{}{}:
	default:
	}
}

// dispatchArrow 方向键优先级:数轴 > 子框 > 菜单 > 多行光标 > 历史。
func (s *lineSource) dispatchArrow(k evKind) {
	if s.box == nil || !s.box.IsActive() {
		return
	}
	s.mu.Lock()
	searching := s.parser.Searching()
	buf, cur := s.parser.Text(), s.parser.Cursor()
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
			buf, cur = s.parser.Text(), s.parser.Cursor()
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
	case s.box.MenuOpen(buf) && !s.box.MenuClosed():
		s.box.MoveSel(buf, d)
		s.box.Redraw(buf, cur)
	default:
		// 多行缓冲:↑↓ 先在逻辑行间移动;单行再翻历史(v3)。
		s.mu.Lock()
		moved := s.parser.buf.MoveVert(d)
		buf, cur = s.parser.Text(), s.parser.Cursor()
		s.mu.Unlock()
		if moved {
			s.box.Redraw(buf, cur)
			return
		}
		s.historyMove(d)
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
	buf, cur := s.parser.Text(), s.parser.Cursor()
	s.mu.Unlock()
	if moved {
		s.box.Redraw(buf, cur)
	}
}

// dispatchEsc Esc 两义(v3 规格):有模态/菜单/子框/数轴 → 关闭;输入框有
// 草稿 → 清空;agent 干活中 → 打断本回合。
func (s *lineSource) dispatchEsc() {
	if s.box != nil && s.box.IsActive() {
		s.mu.Lock()
		buf, cur := s.parser.Text(), s.parser.Cursor()
		s.mu.Unlock()
		switch {
		case s.box.GaugeActive():
			s.box.CloseGauge()
			s.box.Redraw(buf, cur)
		case s.box.PickerActive():
			s.box.ClosePicker()
			s.box.Redraw(buf, cur)
		case s.box.MenuOpen(buf) && !s.box.MenuClosed():
			s.box.CloseMenu()
			s.box.Redraw(buf, cur)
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

// historyMove 翻提示历史(d<0 更旧 / >0 更新);草稿在进入历史时保存,
// 越过最新一条恢复草稿。
func (s *lineSource) historyMove(d int) {
	if d < 0 {
		if s.histIdx == 0 {
			return
		}
		if s.histIdx == s.history.len() {
			s.mu.Lock()
			s.histDraft = s.parser.Text()
			s.mu.Unlock()
		}
		s.histIdx--
		s.setBuffer(s.history.at(s.histIdx))
		return
	}
	if s.histIdx >= s.history.len() {
		return
	}
	s.histIdx++
	text := s.histDraft
	if s.histIdx < s.history.len() {
		text = s.history.at(s.histIdx)
	}
	s.setBuffer(text)
}

// setBuffer 整块换缓冲并重画(历史/搜索共用)。
func (s *lineSource) setBuffer(text string) {
	s.mu.Lock()
	s.parser.SetText(text, -1)
	buf, cur := s.parser.Text(), s.parser.Cursor()
	s.mu.Unlock()
	if s.box != nil {
		s.box.Redraw(buf, cur)
	}
}

// startSearch 进入 Ctrl-R 反向搜索:保存原草稿,空查询先显示原草稿。
func (s *lineSource) startSearch() {
	s.mu.Lock()
	if s.parser.Searching() {
		s.mu.Unlock()
		return
	}
	s.searchOrig = s.parser.Text()
	s.searchPos = s.history.len()
	s.parser.StartSearch()
	s.mu.Unlock()
	s.searchRefresh("", false)
}

// currentQuery 当前搜索词(读循环单线程,不需要锁)。
func (s *lineSource) currentQuery() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parser.SearchQuery()
}

// searchRefresh 按查询词刷新匹配:next=true 从当前匹配向更旧找,
// 否则从最新一条重新找。无匹配时保留原草稿,搜索行显示提示。
func (s *lineSource) searchRefresh(query string, next bool) {
	s.mu.Lock()
	if !s.parser.Searching() {
		s.mu.Unlock()
		return
	}
	from := s.history.len()
	if next {
		from = s.searchPos
	}
	match, idx, ok := s.history.find(query, from)
	if ok {
		s.searchPos = idx
		s.parser.SetText(match, -1)
	} else {
		s.parser.SetText(s.searchOrig, -1)
	}
	buf, cur := s.parser.Text(), s.parser.Cursor()
	s.mu.Unlock()
	if s.box != nil {
		s.box.SetSearch(true, query, ok)
		s.box.Redraw(buf, cur)
	}
}

// finishSearch 退出搜索:restore=true 还原原草稿(取消),否则保留匹配(采用)。
func (s *lineSource) finishSearch(restore bool) {
	s.mu.Lock()
	s.parser.StopSearch()
	if restore {
		s.parser.SetText(s.searchOrig, -1)
	}
	buf, cur := s.parser.Text(), s.parser.Cursor()
	s.mu.Unlock()
	if s.box != nil {
		s.box.SetSearch(false, "", false)
		s.box.Redraw(buf, cur)
	}
}

// dispatchPermission 权限模态按键:↑↓ 选择、⏎ 确认、y/a/n 直按、Esc 拒绝。
func (s *lineSource) dispatchPermission(e inputEvent) {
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
