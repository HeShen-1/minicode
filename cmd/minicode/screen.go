// screen.go — 单一输出管线(#37)。
//
// 整个 TUI 只构造一个 Screen:持一个 writer、一份颜色档位、帧同步与退出
// teardown。lineSource / inputBox / transcript / viewer / busySpinner /
// replChrome / agent.Out / task.Out 全部经它写出——不再各自抓 os.Stdout。
//
// 颜色档位启动时探测一次(NO_COLOR / TERM=dumb / 非 TTY = 剥色),所有 SGR
// 经 colorprofile.Writer 降级;全屏重绘帧用 CSI ?2026h/l 包住防撕裂,
// 流式正文不整帧包裹。退出顺序固定且幂等(?25h 必须在 ?1049l 之后:
// DECTCEM 在 xterm 系终端跨屏保存,先显再切会把主屏的隐藏态恢复回来):
// ?2026l → CSI r → ?1049l → ?25h → 关 paste/键盘协议。
package main

import (
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/term"
)

const (
	frameBegin = "\x1b[?2026h"
	frameEnd   = "\x1b[?2026l"
	scrollAll  = "\x1b[r"
)

// screen 是 TUI 的唯一出口。mu 同时充当全屏输出锁:任何 goroutine 的写
// 都串行经过它,消除多处 writer 各记光标、互相打穿的问题。
type screen struct {
	mu         sync.Mutex
	color      *colorprofile.Writer
	alt        bool
	frameDepth int // Begin/End 嵌套深度:只有最外层关帧
	closed     bool
	proto      *terminalProtocol // #36:teardown 时一并关闭

	// 固定布局几何:EnterAlt 记录;查看器全屏退出后按它恢复滚动区。
	altTop, altBottom int
	fsWasAlt          bool // BeginFullscreen 前是否已在 alt
	fsOpen            bool // 全屏面板开着(#68):期间鼠标上报一律要,不论 REPL 布局
}

// newScreen 构造唯一出口。colorprofile.Detect 读一次环境/TTY,后续只查表。
// 真终端上即使探测为 NoTTY(TERM=dumb),也钳到 ASCII:该档只降级 SGR,
// 光标/滚动区这类控制序列原样转发——否则 alt-screen 会整屏被 ansi.Strip
// 吃掉(纯 SGR 剥色只需要 NoTTY 的文本降级,布局序列不能被剥)。
func newScreen(w io.Writer) *screen {
	if w == nil {
		w = os.Stdout
	}
	s := &screen{
		color: colorprofile.NewWriter(w, os.Environ()),
	}
	if f, ok := w.(term.File); ok && term.IsTerminal(f.Fd()) && s.color.Profile <= colorprofile.NoTTY {
		s.color.Profile = colorprofile.ASCII
	}
	return s
}

// newScreenProfile 测试缝:显式颜色档位,避免 buffer 被 Detect 当非 TTY 剥掉控制序列。
func newScreenProfile(w io.Writer, p colorprofile.Profile) *screen {
	s := newScreen(w)
	s.color = &colorprofile.Writer{Forward: w, Profile: p}
	return s
}

// writer 返回经颜色降级与输出锁的写出口。调用方拿到的 io.Writer 可长期持有。
func (s *screen) writer() io.Writer { return screenWriter{s} }

// dynamicWriter 延迟解析目标 writer:改窗在 alt/line-mode 之间切换时,
// 持有它的 agent.Out / task.Out 不需要重建,自然跟随当前出口(#38)。
type dynamicWriter struct{ get func() io.Writer }

func (d dynamicWriter) Write(p []byte) (int, error) { return d.get().Write(p) }

type screenWriter struct{ s *screen }

func (w screenWriter) Write(p []byte) (int, error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	return w.s.color.Write(p)
}

// BeginFrame / EndFrame 包住一次「整屏重绘」。不支持 ?2026 的终端按约定忽略。
// 嵌套 Begin 不重复发序列;End 由最外层统一关闭(见 frameDepth)。
func (s *screen) BeginFrame() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.frameDepth == 0 {
		_, _ = io.WriteString(s.color, frameBegin)
	}
	s.frameDepth++
}

func (s *screen) EndFrame() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.frameDepth == 0 {
		return
	}
	s.frameDepth--
	if s.frameDepth == 0 {
		_, _ = io.WriteString(s.color, frameEnd)
	}
}

// scrollRegion 设滚动区(top/bottom 1 基)。
func scrollRegion(top, bottom int) string {
	if top <= 0 || bottom < top {
		return ""
	}
	return fmt.Sprintf("\x1b[%d;%dr", top, bottom)
}

// EnterAlt 进固定布局:alt-screen + 藏光标 + 清屏归位 + 设滚动区。幂等。
func (s *screen) EnterAlt(top, bottom int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.altTop, s.altBottom = top, bottom
	if s.alt {
		return
	}
	s.alt = true
	_, _ = io.WriteString(s.color, "\x1b[?1049h\x1b[?25l\x1b[2J\x1b[H"+scrollRegion(top, bottom))
}

// ExitAlt 临时退出 alt-screen(resize 缩到 line-mode 用),不关协议。
// 固定布局的正常退出走 Teardown。
func (s *screen) ExitAlt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.alt {
		return
	}
	s.alt = false
	// CSI r 复位滚动区(评审修复):DECSTBM 在 xterm 系终端跨屏幕缓冲存续,
	// 只发 ?1049l 回主屏会带着 alt 里设的滚动区——与 Teardown 同款收尾。
	// ?25h 必须在 ?1049l 之后:DECTCEM 同样跨屏保存,先显再切回主屏时,
	// xterm 系会把主屏的「隐藏」状态恢复回来,光标就此消失(用户报告的
	// 「输入时光标有时消失」,缩窗 / [ 灌回 scrollback 时触发)。
	_, _ = io.WriteString(s.color, "\x1b[r\x1b[?1049l\x1b[?25h")
}

// BeginFullscreen 把屏幕临时让给全屏子视图(查看器)。两种起点都必须可逆:
//   - REPL 在 alt:复用同一个 alt-screen,只撤掉滚动区并清屏(1049 不是栈,
//     再进一层在多数终端里会把 REPL 的 alt 内容丢掉);
//   - REPL 在 line-mode:进 alt,退出时再离开。
//
// 鼠标上报(#68):全屏面板从行模式打开时也要开——面板在 alt 里,不上报
// 终端就把滚轮合成 ↑↓(同 #36),面板的滚轮滚动退化成一行一步 / 换选中。
// 固定布局起点本来就开着,SetMouse 幂等不写字节。协议是唯一发序列的一方;
// 它的出口是 screenWriter(要拿 s.mu),所以必须在解锁之后再调,见 Teardown。
func (s *screen) BeginFullscreen() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.fsWasAlt = s.alt
	s.fsOpen = true
	s.alt = true
	seq := scrollAll + "\x1b[2J\x1b[H\x1b[?25l"
	if !s.fsWasAlt {
		seq = "\x1b[?1049h" + seq
	}
	_, _ = io.WriteString(s.color, seq)
	proto := s.proto
	s.mu.Unlock()
	proto.SetMouse(true)
}

// EndFullscreen 退出全屏子视图:line-mode 起点回到普通屏;alt 起点留在
// alt 并清屏 + 重设滚动区,调用方随后重绘 header/transcript/footer。
// 鼠标回到面板打开前的 REPL 布局(fsWasAlt 即当时的「固定布局?」)。
func (s *screen) EndFullscreen() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	wasAlt := s.fsWasAlt
	s.fsOpen = false
	s.fsWasAlt = false
	if wasAlt {
		_, _ = io.WriteString(s.color, "\x1b[?25h\x1b[2J\x1b[H"+scrollRegion(s.altTop, s.altBottom))
	} else {
		_, _ = io.WriteString(s.color, "\x1b[?1049l\x1b[?25h") // 显光标在退 alt 之后,理由同 ExitAlt
		s.alt = false
	}
	proto := s.proto
	s.mu.Unlock()
	proto.SetMouse(wasAlt)
}

// mouseForLayout REPL 布局落定时发布鼠标意愿(#68,由 replScreen.publish 调):
// 固定布局要、行模式不要;全屏面板开着时面板说了算,这里不改——改窗重排
// 可能与面板并发(plan 模态在 agent goroutine 上开),意愿以面板为先。
func (s *screen) mouseForLayout(fixed bool) {
	s.mu.Lock()
	wanted := fixed || s.fsOpen
	proto := s.proto
	s.mu.Unlock()
	proto.SetMouse(wanted)
}

// ForceExitAlt #43:[ 灌回 scrollback 时已经直接写了 ?1049l,这里只同步内存
// 状态(不再写字节),避免 Teardown 重复退 alt 或后续 EnterAlt 误判已在 alt。
func (s *screen) ForceExitAlt() {
	s.mu.Lock()
	s.alt = false
	s.fsWasAlt = false
	s.mu.Unlock()
}

// Teardown 退出时的统一收尾(正常退出 / Ctrl-C / 错误返回都走它)。
// 顺序固定:关帧 → 复位滚动区 → 退 alt-screen → 显光标 → 关键盘协议。
// 幂等:重复调用不写任何字节。
//
// 协议关闭必须放到解锁之后:proto 的 out 通常就是 screenWriter,持 s.mu
// 再写回自己会自锁(Go Mutex 不可重入),退出会挂死并把终端留在 alt。
func (s *screen) Teardown() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	var seq string
	if s.frameDepth > 0 {
		seq += frameEnd
		s.frameDepth = 0
	}
	if s.alt {
		seq += scrollAll + "\x1b[?1049l" // 退 alt 之后再显光标,理由见 ExitAlt
		s.alt = false
	}
	seq += "\x1b[?25h"
	_, _ = io.WriteString(s.color, seq)
	proto := s.proto
	s.mu.Unlock()
	if proto != nil {
		proto.Disable()
	}
}
