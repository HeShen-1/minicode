// termproto.go — TTY 终端协议协商(#36)。
//
// terminput.go 已经能解析 bracketed paste 与 kitty/modifyOtherKeys 的
// Shift+Enter,但此前从没开启过——真机上多行粘贴被逐行当 Enter 提交,
// Shift+Enter 也只有 Alt+Enter 兜底。这里补最小的开启/关闭序列:
// TTY cbreak 成功后开,退出/信号/错误经 lineSource.Restore 关,且幂等。
// 不支持的终端按约定忽略未知序列,不报错、不阻塞。
//
// 鼠标追踪(#68)是协议里可独立开关的子状态:固定布局与全屏面板需要它,
// 行模式不需要;由布局方(replScreen.publish / screen 全屏进出)发布
// 「想不想要」(SetMouse),Enable 按该意愿决定带不带。
package main

import (
	"io"
	"sync"
)

const (
	pasteEnable  = "\x1b[?2004h"
	pasteDisable = "\x1b[?2004l"

	// kitty keyboard protocol:push 一个增强标志位,退出弹栈。
	kittyEnable  = "\x1b[>1u"
	kittyDisable = "\x1b[<u"

	// xterm modifyOtherKeys:2 = 修饰键编码开,0 = 恢复。
	modifyEnable  = "\x1b[>4;2m"
	modifyDisable = "\x1b[>4;0m"

	// 鼠标追踪(1000 = 普通按键/滚轮,1006 = SGR 编码)。动机:不开追踪时
	// 终端会把 alt-screen 里的滚轮合成 ↑↓,落进输入区切历史;开了之后
	// 滚轮以 ESC[<64/65;x;yM 到达,解析器出 evWheel,各层把它当滚动用。
	// 只开 1000 不开 1002/1003:不需要拖拽/移动事件,少打扰读循环。
	// 行模式不开(#68):那里滚轮从不被消费,开了只会挡住原生选字与
	// 原生 scrollback 滚动。
	mouseEnable  = "\x1b[?1000h\x1b[?1006h"
	mouseDisable = "\x1b[?1006l\x1b[?1000l"
)

// terminalProtocol 持有开启状态,保证「只开一次、只关一次」。
// 重复 Restore(REPL defer + 读循环 defer 都会调)只发一次关闭序列。
type terminalProtocol struct {
	mu  sync.Mutex
	out io.Writer
	on  bool

	mouseWanted bool // 布局发布:固定布局 true,行模式 false(#68)
	mouseOn     bool // 终端当前是否真的开着追踪
}

func newTerminalProtocol(out io.Writer) *terminalProtocol {
	return &terminalProtocol{out: out}
}

// SetMouse 发布当前布局要不要鼠标追踪(#68)。协议开着时只发鼠标那一段的
// 差量,不动 paste / 键盘协议;没开着只记下意愿,留给下一次 Enable。幂等。
func (p *terminalProtocol) SetMouse(wanted bool) {
	if p == nil || p.out == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mouseWanted = wanted
	if !p.on || p.mouseOn == wanted {
		return
	}
	p.mouseOn = wanted
	if wanted {
		_, _ = io.WriteString(p.out, mouseEnable)
	} else {
		_, _ = io.WriteString(p.out, mouseDisable)
	}
}

// Enable 向 stdout 写开启序列。非 TTY 不构造本对象,零输出。
// 鼠标按 mouseWanted 决定:$EDITOR 让位后的重武装由此回到当前布局的状态。
func (p *terminalProtocol) Enable() {
	if p == nil || p.out == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.on {
		return
	}
	p.on = true
	p.mouseOn = p.mouseWanted
	seq := pasteEnable + kittyEnable + modifyEnable
	if p.mouseOn {
		seq += mouseEnable
	}
	_, _ = io.WriteString(p.out, seq)
}

// Disable 关闭协议并弹栈:先键盘协议后 paste,退出后终端回到默认输入模式。
// 鼠标开着才关,关后终端一定不再上报——任何退出路径都不残留。
func (p *terminalProtocol) Disable() {
	if p == nil || p.out == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.on {
		return
	}
	p.on = false
	seq := modifyDisable + kittyDisable + pasteDisable
	if p.mouseOn {
		seq = mouseDisable + seq
	}
	p.mouseOn = false
	_, _ = io.WriteString(p.out, seq)
}
