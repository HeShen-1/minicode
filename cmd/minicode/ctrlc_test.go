package main

import (
	"bytes"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 三态分级判定是纯函数(#41):层 > 运行 > 缓冲,穷举所有状态组合。
func TestDecideCtrlC(t *testing.T) {
	cases := []struct {
		name string
		st   ctrlCState
		want ctrlCAction
	}{
		{"层开着且运行中=取消层", ctrlCState{true, true, true}, ctrlCCancelLayer},
		{"层开着且缓冲非空=取消层", ctrlCState{true, false, false}, ctrlCCancelLayer},
		{"层开着且缓冲空=取消层", ctrlCState{true, false, true}, ctrlCCancelLayer},
		{"运行中缓冲非空=打断", ctrlCState{false, true, false}, ctrlCInterrupt},
		{"运行中缓冲空=打断", ctrlCState{false, true, true}, ctrlCInterrupt},
		{"空闲缓冲非空=清空", ctrlCState{false, false, false}, ctrlCClearBuffer},
		{"空闲缓冲空=守卫", ctrlCState{false, false, true}, ctrlCExitGuard},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := decideCtrlC(c.st); got != c.want {
				t.Fatalf("got %d want %d", got, c.want)
			}
		})
	}
}

// exitGuard 计时状态(注入 now):窗口内二次确认退出,超时失能回到初始态。
func TestExitGuard(t *testing.T) {
	t0 := time.Unix(0, 0)
	window := 2 * time.Second
	var g exitGuard
	if g.press(t0, window) {
		t.Fatal("首按不该退出")
	}
	if !g.armed {
		t.Fatal("首按应武装守卫")
	}
	if !g.press(t0.Add(time.Second), window) {
		t.Fatal("窗口内二次按应确认退出")
	}
	if g.armed {
		t.Fatal("确认后应复位")
	}

	// 超时后首次按只是重新武装,不是退出。
	g = exitGuard{}
	g.press(t0, window)
	if !g.expire(t0.Add(3*time.Second), window) {
		t.Fatal("超窗应失能")
	}
	if g.armed {
		t.Fatal("失能后不该仍武装")
	}
	if g.press(t0.Add(3*time.Second), window) {
		t.Fatal("超时后首次按不该退出")
	}
}

// Ctrl-C / Ctrl-L 作为事件从 parser 出来,不进缓冲、不发 EOF(#41)。
func TestParserCtrlCAndCtrlL(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	p.buf.Insert("abc")
	evs := feedAll(t, p, "\x03\x0c")
	if len(evs) != 2 || evs[0].Kind != evCtrlC || evs[1].Kind != evCtrlL {
		t.Fatalf("want evCtrlC,evCtrlL, got %+v", evs)
	}
	if got := p.Text(); got != "abc" {
		t.Fatalf("Ctrl-C/Ctrl-L 不该动缓冲, got %q", got)
	}
}

// 权限模态/搜索里的 Ctrl-C 仍按「取消当前层」走,不污染编辑缓冲(#41)。
func TestParserCtrlCInLayers(t *testing.T) {
	p := newInputParser()
	p.SetModal(true)
	if evs := feedAll(t, p, "\x03"); len(evs) != 1 || evs[0].Kind != evEsc {
		t.Fatalf("模态 Ctrl-C 应为 evEsc, got %+v", evs)
	}
	p.SetModal(false)
	p.StartSearch()
	if evs := feedAll(t, p, "\x03"); len(evs) != 1 || evs[0].Kind != evSearchCancel {
		t.Fatalf("搜索 Ctrl-C 应为 evSearchCancel, got %+v", evs)
	}
}

func newDispatchSrc() *lineSource {
	return &lineSource{
		lines:       make(chan string),
		modeKeys:    make(chan struct{}, 1),
		picks:       make(chan string, 1),
		interrupts:  make(chan struct{}, 1),
		exits:       make(chan struct{}, 1),
		redraws:     make(chan struct{}, 1),
		helps:       make(chan struct{}, 1),
		viewers:     make(chan struct{}, 1),
		scrollbacks: make(chan struct{}, 1),
		history:     newPromptHistory(),
		parser:      newInputParser(),
		out:         &bytes.Buffer{},
	}
}

// 两段式退出的端到端派发:空闲缓冲空首按提示不退出,二次按退出(#41)。
func TestDispatchCtrlCExitGuard(t *testing.T) {
	src := newDispatchSrc()
	src.dispatch([]inputEvent{{Kind: evCtrlC}})
	select {
	case <-src.Exits():
		t.Fatal("首按不该退出")
	default:
	}
	src.dispatch([]inputEvent{{Kind: evCtrlC}})
	select {
	case <-src.Exits():
	default:
		t.Fatal("二次按应退出")
	}
}

// 空闲缓冲非空首按清空但不退出,二次按才退出;草稿不进历史(#41)。
func TestDispatchCtrlCClearBuffer(t *testing.T) {
	src := newDispatchSrc()
	src.parser.SetText("草稿", -1)
	src.dispatch([]inputEvent{{Kind: evCtrlC}})
	if got := src.parser.Text(); got != "" {
		t.Fatalf("首按应清空缓冲, got %q", got)
	}
	if src.history.len() != 0 {
		t.Fatal("清空不该把草稿写进历史")
	}
	select {
	case <-src.Exits():
		t.Fatal("首按不该退出")
	default:
	}
	src.dispatch([]inputEvent{{Kind: evCtrlC}})
	select {
	case <-src.Exits():
	default:
		t.Fatal("二次按应退出")
	}
}

// 运行中 Ctrl-C = 打断,不动缓冲、不退出(#41)。
func TestDispatchCtrlCInterrupt(t *testing.T) {
	src := newDispatchSrc()
	src.SetRunning(true)
	src.parser.SetText("预打字", -1)
	src.dispatch([]inputEvent{{Kind: evCtrlC}})
	select {
	case <-src.Interrupts():
	default:
		t.Fatal("运行中 Ctrl-C 应发打断信号")
	}
	select {
	case <-src.Exits():
		t.Fatal("运行中 Ctrl-C 不该退出")
	default:
	}
	if got := src.parser.Text(); got != "预打字" {
		t.Fatalf("打断不该清空缓冲, got %q", got)
	}
}

// 框常驻时(用户 2026-11-24):忙时 Esc = 打断而非清草稿;空闲时 Esc 仍清草稿。
func TestDispatchEscBusyKeepsDraft(t *testing.T) {
	withTheme(t, theme.Plain())
	var buf bytes.Buffer
	src := newDispatchSrc()
	src.box = newInputBox(&buf, func() int { return 80 })
	src.box.alt = &altLayout{height: 30, width: 80}
	src.box.th = theme.Plain()
	src.box.active = true
	src.SetRunning(true)
	src.parser.SetText("预打字", -1)
	src.dispatch([]inputEvent{{Kind: evEsc}})
	select {
	case <-src.Interrupts():
	default:
		t.Fatal("框在场且忙时 Esc 应发打断信号")
	}
	if got := src.parser.Text(); got != "预打字" {
		t.Fatalf("忙时 Esc 不该清空预打字, got %q", got)
	}
	// 空闲:Esc 回到清草稿语义
	src.SetRunning(false)
	src.dispatch([]inputEvent{{Kind: evEsc}})
	if got := src.parser.Text(); got != "" {
		t.Fatalf("空闲 Esc 应清空草稿, got %q", got)
	}
}

// Ctrl-L 投递整屏重画信号,合并不阻塞(#41)。
func TestDispatchCtrlLRedraw(t *testing.T) {
	src := newDispatchSrc()
	src.dispatch([]inputEvent{{Kind: evCtrlL}, {Kind: evCtrlL}})
	select {
	case <-src.Redraws():
	default:
		t.Fatal("Ctrl-L 应发重画信号")
	}
	select {
	case <-src.Redraws():
		t.Fatal("连续 Ctrl-L 应合并为一枚重画信号")
	default:
	}
}

// 打字撤销待确认的退出守卫(#41):守卫中打字后,再按一次只重新武装不退出。
func TestDisarmExitOnTyping(t *testing.T) {
	src := newDispatchSrc()
	src.dispatch([]inputEvent{{Kind: evCtrlC}}) // 武装
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "x"}})
	src.parser.ClearBuffer()                    // 模拟提交后缓冲归空
	src.dispatch([]inputEvent{{Kind: evCtrlC}}) // 应只重新武装
	select {
	case <-src.Exits():
		t.Fatal("打字后首次按不该退出")
	default:
	}
}
