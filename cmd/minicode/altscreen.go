// altscreen.go — 固定布局(用户 2026-11-19 选 C):alt-screen 里把屏幕切成三段——
// 第 1 行固定 header(minicode 身份/模型/目录),中间是 transcript 滚动区
// (输出只滚这里),底部若干行固定放输入框与状态行。
//
// 不引 bubbletea:进 alt-screen、设滚动区、用绝对光标定位画输入框,其余仍是
// 原来的行式事件循环。非 TTY / 纸白(none 框)继续走老 line-mode 路径。
package main

import "fmt"

// altMode 报告当前是否在固定布局(主循环据此决定 header 刷新与回显口径)。
var altMode bool

const (
	altHeaderRows = 1 // 第 1 行:固定身份栏
	altFooterRows = 9 // 底部预留:输入框(含菜单/子框最多数行)+ 状态行
)

// altLayout 是当前终端的几何;height/width 来自 lineSource 探测。
type altLayout struct {
	height int
	width  int
}

// usable 判断是否值得切固定布局:太矮就退回 line-mode。
func usableAlt(height int) bool { return height >= altHeaderRows+altFooterRows+6 }

func (l altLayout) regionTop() int    { return altHeaderRows + 1 }
func (l altLayout) regionBottom() int { return l.height - altFooterRows }

func (l altLayout) enter() string { return "\x1b[?1049h\x1b[?25l" }
func (l altLayout) exit() string  { return "\x1b[?25h\x1b[?1049l" }

// setup 清屏、归位、设滚动区(header 与 footer 不随输出滚动)。
func (l altLayout) setup() string {
	return fmt.Sprintf("\x1b[2J\x1b[H\x1b[%d;%dr", l.regionTop(), l.regionBottom())
}

// headerText 固定身份栏:模型/目录始终在屏顶,不再被滚动推出可视区。
func (l altLayout) headerText(model, dir string) string {
	return "minicode · " + model + " · " + dir
}

// at 把光标移到绝对 (row, col),1 基。
func at(row, col int) string { return fmt.Sprintf("\x1b[%d;%dH", row, col) }

// clearRow 清掉指定整行(保留光标在该行首)。
func clearRow(row int) string { return at(row, 1) + "\x1b[2K" }
