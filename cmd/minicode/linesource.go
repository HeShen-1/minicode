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
	"sync"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/HeShen-1/minicode/internal/permission"
)

// lineSource 是 REPL 的行源。lines 语义同旧 Scanner 行通道(权限问询的
// y/a/N 也走它);modeKeys 是 Shift+Tab 信号(容量 1,忙时合并不阻塞解析)。
type lineSource struct {
	in          *os.File
	out         io.Writer
	lines       chan string
	modeKeys    chan struct{}
	picks       chan string              // 候选子框的选中值(/resume,#33)
	overlay     chan inputEvent          // 全屏查看器事件通道(#33);nil=关闭,非 nil 时 dispatch 全量转发
	interrupts  chan struct{}            // 干活中 Esc 打断(v3);容量 1,合并
	exits       chan struct{}            // #41:两段式 Ctrl-C 二次确认退出;容量 1
	redraws     chan struct{}            // #41:Ctrl-L 整屏重画;容量 1,合并
	helps       chan struct{}            // #42:? 快捷键面板(仅空缓冲);容量 1
	viewers     chan struct{}            // #43:空闲 Ctrl-O 全场 transcript 查看器;容量 1
	scrollbacks chan struct{}            // #43:[ 灌回 scrollback 后会话转 line-mode;容量 1
	editors     chan struct{}            // #45:Ctrl-G 外部编辑器改写缓冲;容量 1
	todos       chan struct{}            // #47:Ctrl-T todo 全屏面板;容量 1
	undos       chan struct{}            // #58:空闲空缓冲双 Esc 撤销;容量 1
	diffViewReq chan permission.Request  // #50:权限模态「查看完整 diff」请求(agent goroutine 消费)
	diffViewer  func(permission.Request) // #50:全屏 diff 查看器回调(由 repl 注入,持有 screen)
	permMode    func() permission.Mode   // 落槌时档位;default 时模态提示「a 仅本次」(nil = 非 default)
	pickerType  func(string)             // #52:子框内打字即时过滤(/resume),由 repl 注入
	restore     func()                   // TTY 时还原 termios;非 TTY(或 cbreak 失败)为 nil → Scanner 路径
	proto       *terminalProtocol        // TTY 时开启/关闭 bracketed paste 与增强键盘协议(#36)
	gate        *readerGate              // 读循环让位闸(#45/#43 评审 P1):$EDITOR 独占 stdin 期间不再抢键
	box         *inputBox                // TTY 且主题带框时的输入框渲染器(#31);nil = 传统行回显
	notify      *notifier                // #46:权限等待 BEL(TTY 专属,非 TTY nil)

	permBellKey   string      // #46:本次权限等待的去重 key
	permBellTimer *time.Timer // #46:等待超 2s 才响,落槌即取消

	history   *promptHistory // 提示历史(v3);非 TTY 也保留内存态
	histIdx   int            // 历史浏览位置:len = 草稿
	histDraft string         // 进入历史前保存的草稿

	searchOrig string // Ctrl-R 开始前的草稿
	searchPos  int    // 当前匹配在历史中的下标

	perm      *permWait // 挂起的权限模态(v3)
	permAbort bool      // 本轮已取消:后续 Ask 直接拒绝,不再弹窗

	running bool // agent 正在跑:Esc 才具有「打断」语义(v3)

	toolToggle func() // Ctrl-O 展开/收起最近工具输出(v3)

	mu         sync.Mutex   // 保护 parser:读循环与 Current() 并发访问
	outMu      sync.Mutex   // 权限文本三段式的写串行(问询端 vs 读循环,#38)
	escTimer   *time.Timer  // 孤立 ESC 判定器(30ms;fd deadline 对 TTY 不可靠)
	escUndoAt  time.Time    // #58:上一次孤立 Esc 的时刻,用于 500ms 双 Esc 判定
	escEscUndo bool         // #58:[ui].esc_esc_undo;false 关闭双 Esc 撤销
	parser     *inputParser // TTY 路径的字节→事件状态机(含编辑缓冲)

	queue messageQueue // #44C:忙时消息队列(mu 保护,不落盘)

	// #41 两段式 Ctrl-C 状态(读循环单线程持有,计时器回调经 mu 复核)。
	exitGuard exitGuard     // 二次确认计时状态
	guardMs   time.Duration // [ui].exit_guard_ms,0 = 默认 2000
	hintTimer *time.Timer   // 提示消失定时器(与守卫窗口同长)
}

// newLineSource 造行源并探测终端:termios 可读可写才进 cbreak。
func newLineSource(in *os.File, out io.Writer) *lineSource {
	src := &lineSource{
		in:          in,
		out:         out,
		lines:       make(chan string),
		modeKeys:    make(chan struct{}, 1),
		picks:       make(chan string, 1),
		interrupts:  make(chan struct{}, 1),
		exits:       make(chan struct{}, 1),
		redraws:     make(chan struct{}, 1),
		helps:       make(chan struct{}, 1),
		viewers:     make(chan struct{}, 1),
		scrollbacks: make(chan struct{}, 1),
		editors:     make(chan struct{}, 1),
		todos:       make(chan struct{}, 1),
		undos:       make(chan struct{}, 1),
		escEscUndo:  true, // #58:默认开;[ui].esc_esc_undo 可关
		diffViewReq: make(chan permission.Request, 1),
		history:     newPromptHistory(),
		parser:      newInputParser(),
	}
	src.restore = enableCbreak(in.Fd()) // nil = 非 TTY 或 ioctl 失败 → Scanner 路径
	if src.restore != nil {             // 历史只服务交互路径:评测/管道不碰用户 home
		src.gate = newReaderGate() // TTY 才需要让位闸(评审 P1)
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

// Undos #58:空闲空缓冲连按两次 Esc 的撤销通道;主循环消费并调 /undo。
func (s *lineSource) Undos() <-chan struct{} { return s.undos }

// SetEscEscUndo #58:配置 [ui].esc_esc_undo 开关(false 关闭双 Esc 撤销)。
func (s *lineSource) SetEscEscUndo(on bool) { s.escEscUndo = on }

// Exits #41:两段式 Ctrl-C 二次确认后的退出通道。主循环消费;非 TTY 永不投递。
func (s *lineSource) Exits() <-chan struct{} { return s.exits }

// Redraws #41:Ctrl-L 整屏重画通道。容量 1 合并,主循环消费。
func (s *lineSource) Redraws() <-chan struct{} { return s.redraws }

// Helps #42:? 快捷键面板通道。容量 1 合并,主循环消费。
func (s *lineSource) Helps() <-chan struct{} { return s.helps }

// Viewers #43:空闲 Ctrl-O 全场查看器通道;非 TTY 永不投递。
func (s *lineSource) Viewers() <-chan struct{} { return s.viewers }

// Scrollbacks #43:[ 灌回 scrollback 后请求会话转 line-mode。
func (s *lineSource) Scrollbacks() <-chan struct{} { return s.scrollbacks }

// Editors #45:Ctrl-G 外部编辑器通道,主循环消费(它有 screen 与终端控制权)。
func (s *lineSource) Editors() <-chan struct{} { return s.editors }

// Todos #47:Ctrl-T todo 全屏面板通道,主循环消费。
func (s *lineSource) Todos() <-chan struct{} { return s.todos }

// SetBufferText #45:外部编辑器成功后整块替换缓冲(SetText 自带一步撤销),
// 并整框重画;多行内容按现有软换行布局落框。
func (s *lineSource) SetBufferText(text string) {
	s.mu.Lock()
	s.parser.SetText(text, -1)
	buf, cur := s.parser.View()
	s.mu.Unlock()
	if s.box != nil && s.box.IsActive() {
		s.box.Redraw(buf, cur)
	}
}

// SetPasteFoldMin #40:[ui].paste_fold_min_lines 注入(0 = 关闭折叠)。
// 启动装配期调用,读循环尚未启动。
func (s *lineSource) SetPasteFoldMin(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.parser.SetPasteFoldMin(n)
}

// SetPasteImage 注入 [ui].paste_image 档位(off|key|auto)。启动装配期调用。
func (s *lineSource) SetPasteImage(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.parser.SetPasteImage(mode)
}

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
	if s.box != nil {
		s.box.SetBusy(v) // #42:框底键位行切到打断键
	}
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
	buf, cur := s.parser.View()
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
	buf, cur := s.parser.View()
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
// 读经 readerGate(#45/#43 评审 P1):$EDITOR 期间让位,不抢子进程的键。
func (s *lineSource) runTTY() {
	defer s.Restore()
	buf := make([]byte, 256)
	for {
		var n int
		var err error
		if s.gate != nil {
			n, err = s.gate.read(s.in, buf)
		} else {
			n, err = s.in.Read(buf)
		}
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

// SuspendReader/ResumeReader 让位/收回 stdin(#45 Ctrl-G、#43 v 的
// $EDITOR 要独占终端输入;读循环阻塞在 read() 会抢走编辑器的键)。
func (s *lineSource) SuspendReader() {
	if s.gate != nil {
		s.gate.suspend()
	}
}

func (s *lineSource) ResumeReader() {
	if s.gate != nil {
		s.gate.resume()
	}
}

// Current 当前编辑缓冲的展示形态:Shift+Tab 重绘提示行时不丢用户已敲的字,
// 大段粘贴显示为 chip(#40)。与解析互斥——parser 归读循环写,主循环跨 goroutine 读。
func (s *lineSource) Current() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	view, _ := s.parser.View()
	return view
}

// CurrentCursor 当前光标(rune 下标);与 Current 同锁。
func (s *lineSource) CurrentCursor() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parser.Cursor()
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
			s.disarmExit() // #41:一打字就撤销退出守卫,提示随之消失
			s.mu.Lock()    // #58:一打字就撤销双 Esc 撤销的武装
			s.escUndoAt = time.Time{}
			s.mu.Unlock()
			if s.box != nil && s.box.IsActive() && s.box.PickerActive() &&
				s.pickerType != nil && e.Kind == evEcho && len(e.Text) == 1 {
				s.pickerType(e.Text) // #52:子框内输入即过滤,字符不进缓冲
				continue
			}
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf, cur := s.parser.View()
				s.mu.Unlock()
				s.box.CloseGauge()   // 开始打字即收数轴(#33)
				s.box.ClosePicker()  // 开始打字即收子框(#33)
				s.box.ReopenMenu()   // 输入变化重开菜单(Esc 收起后,再敲键重现)
				s.box.Live(buf, cur) // 回看中一打字就回到实时
				s.box.Redraw(buf, cur)
			} else if s.IsRunning() && s.box != nil {
				// agent 干活期间的预打字(#38):显示在输入框草稿区,不进 transcript。
				s.mu.Lock()
				buf, cur := s.parser.View()
				s.mu.Unlock()
				if !s.box.Draft(buf, cur) {
					fmt.Fprint(s.out, e.Text) // 矮屏 line-mode:Draft 没画,退回逐字回显
				}
			} else {
				fmt.Fprint(s.out, e.Text)
			}
		case evLine:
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
				// 用户 2026-11-24 定:alt-screen 下提交不收框——agent 干活期间
				// 输入框留在底部,可预打字(Claude Code 同形态);line-mode 维持 Collapse。
				if s.box.InAlt() {
					s.box.KeepBox(display) // 回显折叠为 chip(#40);落盘/模型仍拿完整原文
				} else {
					s.box.Collapse(display)
				}
			}
			s.history.add(text)
			s.histIdx = s.history.len()
			s.histDraft = ""
			if s.EnqueueIfRunning(text) { // #44C:忙时 Enter = 入队(不 steering),输入行清空
				if s.box != nil && s.box.IsActive() {
					// 框常驻(用户 2026-11-24):入队后缓冲已清,重画空框
					s.box.Redraw("", 0)
				} else if s.box != nil {
					s.box.ClearDraft()
				}
				continue
			}
			s.lines <- text
		case evPageUp, evPageDown:
			// 对话回看:PageUp 上翻 / PageDown 下翻;无框(非 TTY/矮屏)忽略。
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf, cur := s.parser.View()
				s.mu.Unlock()
				delta := 1
				if e.Kind == evPageUp {
					delta = -1
				}
				s.box.Scroll(delta, buf, cur)
			}
		case evWheel:
			// 鼠标滚轮只滚动对话区,不碰输入区(不切历史、不动光标)。
			if s.box != nil && s.box.IsActive() && e.Lines != 0 {
				s.mu.Lock()
				buf, cur := s.parser.View()
				s.mu.Unlock()
				s.box.ScrollLines(e.Lines, buf, cur)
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
			if s.IsRunning() && s.QueueLen() > 0 { // #44C:Del 删除队列选中项
				s.QueueDelete()
				continue
			}
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				changed := s.parser.buf.Delete()
				buf, cur := s.parser.View()
				s.mu.Unlock()
				if changed {
					s.box.Redraw(buf, cur)
				}
			}

		case evChanged, evMove:
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf, cur := s.parser.View()
				s.mu.Unlock()
				s.box.Redraw(buf, cur)
			} else if s.IsRunning() && s.box != nil {
				s.mu.Lock()
				buf, cur := s.parser.View()
				s.mu.Unlock()
				s.box.Draft(buf, cur)
			}
		case evCtrlO: // #43:忙=展开最近工具(旧语义);空闲=全场查看器
			if s.IsRunning() {
				if s.toolToggle != nil {
					s.toolToggle()
					// 展开/收起会重画 transcript 并把光标留在滚动区;输入框在场时
					// 要把光标还给打字点,否则接着敲字看不见光标。
					if s.box != nil && s.box.IsActive() {
						s.mu.Lock()
						buf, cur := s.parser.View()
						s.mu.Unlock()
						s.box.Redraw(buf, cur)
					}
				}
			} else {
				select {
				case s.viewers <- struct{}{}:
				default:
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
		case evCtrlC: // #41:分级(取消层/打断/清空/两段式退出)
			s.dispatchCtrlC()
		case evCtrlL: // #41:整屏重画信号,交给主循环(它有 screen/布局)
			select {
			case s.redraws <- struct{}{}:
			default:
			}
		case evHelp: // #42:空缓冲 ? 开快捷键面板,走主循环(它有 screen)
			select {
			case s.helps <- struct{}{}:
			default:
			}
		case evWordLeft, evWordRight, evWordDelete, evWordBackspace, evUndo, evRedo: // #45
			s.dispatchEditorKey(e.Kind)
		case evEditor: // #45:Ctrl-G 外部编辑器,走主循环
			select {
			case s.editors <- struct{}{}:
			default:
			}
		case evTodo: // #47:Ctrl-T todo 全屏面板,走主循环
			select {
			case s.todos <- struct{}{}:
			default:
			}
		case evPasteImage: // 粘贴图片:读系统剪贴板(见 linesource_paste_image.go)
			s.disarmExit()
			s.handlePasteImage(e)
		case evTab: // 斜杠补全(#31 实机反馈):就地改缓冲并整框重画;
			// 不在命令上下文时是 no-op——制表符永远不进缓冲。
			// 公共前缀=已敲内容时,继续 Tab 在候选间循环到全名(#33 实机反馈)。
			if s.box != nil && s.box.IsActive() {
				s.mu.Lock()
				buf, cur := s.parser.View()
				if comp, ok := completeAt(buf, cur, s.box.Files()); ok { // #44A:@ 补全优先
					s.parser.SetText(comp, -1)
					buf = comp
				} else if comp, ok := completeSlash(buf); ok {
					s.parser.SetText(comp, -1)
					buf = comp
				} else if s.box.MenuOpen(buf, cur) {
					if name, ok := s.box.CycleSel(buf, cur); ok {
						s.parser.SetText(name, -1)
						buf = name
					}
				}
				cur = s.parser.Cursor()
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

// dispatchEditorKey #45:词移动/删词/撤销/重做后整框重画(框不在场时草稿同步)。
func (s *lineSource) dispatchEditorKey(k evKind) {
	s.mu.Lock()
	var changed bool
	switch k {
	case evWordLeft:
		changed = s.parser.WordLeft()
	case evWordRight:
		changed = s.parser.WordRight()
	case evWordDelete:
		changed = s.parser.DeleteWordRight()
	case evWordBackspace:
		changed = s.parser.DeleteWordLeft()
	case evUndo:
		changed = s.parser.Undo()
	case evRedo:
		changed = s.parser.Redo()
	}
	buf, cur := s.parser.View()
	s.mu.Unlock()
	if !changed {
		return
	}
	if s.box != nil && s.box.IsActive() {
		s.box.Redraw(buf, cur)
	} else if s.IsRunning() && s.box != nil {
		s.box.Draft(buf, cur)
	}
}

// activeLayer 报告当前是否有「层」开着(#41):数轴/子框/菜单。权限模态与
// 搜索由 inputParser 路由(evEsc/evSearchCancel),查看器由 overlay 路由,
// 都不会走到 dispatchCtrlC,故这里只看输入框的层。
func (s *lineSource) activeLayer() bool {
	if s.box == nil || !s.box.IsActive() {
		return false
	}
	buf, cur := s.parserText()
	return s.box.GaugeActive() || s.box.PickerActive() ||
		(s.box.MenuOpen(buf, cur) && !s.box.MenuClosed())
}

// parserText 取缓冲+光标快照(锁内);dispatch 各分支共用。
func (s *lineSource) parserText() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.parser.View()
}

// dispatchCtrlC 两段式 Ctrl-C(#41):分级判定收在 decideCtrlC 纯函数里,
// 这里只负责按动作取状态、执行副作用。所有状态在 mu 内取齐后释放再动作。
func (s *lineSource) dispatchCtrlC() {
	layerOpen := s.activeLayer()
	s.mu.Lock()
	running := s.running
	empty := s.parser.buf.Len() == 0
	action := decideCtrlC(ctrlCState{LayerOpen: layerOpen, Running: running, BufferEmpty: empty})
	s.mu.Unlock()

	switch action {
	case ctrlCCancelLayer:
		s.cancelActiveLayer()
	case ctrlCInterrupt:
		select {
		case s.interrupts <- struct{}{}:
		default:
		}
	case ctrlCClearBuffer:
		s.mu.Lock()
		s.parser.ClearBuffer()
		s.mu.Unlock()
		if s.box != nil && s.box.IsActive() {
			s.box.Redraw("", 0)
		}
		s.armExit("已清空 · 再按退出")
	case ctrlCExitGuard:
		s.armExit("再按一次退出")
	}
}

// cancelActiveLayer 取消当前层(与 Esc 的层取消分支同义,#41)。
func (s *lineSource) cancelActiveLayer() {
	if s.box == nil || !s.box.IsActive() {
		return
	}
	buf, cur := s.parserText()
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
// #58:空闲 + 空缓冲 + 无菜单/子框/数轴 + agent 不忙时,500ms 内连按两次
// Esc = 撤销一问;其余情形维持单 Esc 语义(取消层/清草稿/打断)。
func (s *lineSource) fireEsc() {
	s.mu.Lock()
	s.escTimer = nil
	if !s.parser.EscArmed() {
		s.mu.Unlock()
		return
	}
	ev := s.parser.TakeEsc()
	now, prev := time.Now(), s.escUndoAt
	allowed := s.escEscUndo && !s.running && s.perm == nil
	if allowed {
		buf, cur := s.parser.View()
		allowed = buf == ""
		if allowed && s.box != nil && s.box.IsActive() {
			allowed = !s.box.GaugeActive() && !s.box.PickerActive() && !s.box.MenuOpen(buf, cur)
		}
	}
	if allowed && !prev.IsZero() && now.Sub(prev) <= 500*time.Millisecond {
		s.escUndoAt = time.Time{}
		s.mu.Unlock()
		select {
		case s.undos <- struct{}{}:
		default:
		}
		return
	}
	if allowed {
		s.escUndoAt = now
	} else {
		s.escUndoAt = time.Time{}
	}
	s.mu.Unlock()
	if ev != nil {
		s.dispatch([]inputEvent{*ev})
	}
}
