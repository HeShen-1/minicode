// altscreen.go — 固定布局(用户 2026-11-19 选 C):alt-screen 里把屏幕切成三段——
// 第 1 行固定 header(minicode 身份/模型/目录),中间是 transcript 滚动区
// (输出只滚这里),底部若干行固定放输入框与状态行。
//
// 不引 bubbletea:进 alt-screen、设滚动区、用绝对光标定位画输入框,其余仍是
// 原来的行式事件循环。非 TTY / 纸白(none 框)继续走老 line-mode 路径。
package main

import "fmt"

const (
	altHeaderRows = 1 // 第 1 行:固定身份栏
	altFooterRows = 9 // 底栏上限:长稿/菜单/权限模态临时扩展到这里
	// altFooterMin 紧凑底栏(#65):单行输入框(顶/内容/底 3 行)+ 状态行 1 行。
	// 9 行预留里余下的 5 行还给正文,80×24 下正文从 14 行扩到 19 行。
	altFooterMin = 4
)

// altLayout 是当前终端的几何;height/width 来自 lineSource 探测。
// body > 0 时滚动区下边界扩到 bodyBottom(紧凑底栏之上);0 = 旧几何,
// 让既有测试与调用 layoutFor 的路径逐字节不变。
type altLayout struct {
	height int
	width  int
	body   int // 滚动区下边界;0 = 退回 regionBottom()
}

// layoutFor 由终端尺寸算固定布局(纯函数,#35):改动窗口后只需重算这一份,
// header/滚动区/输入框/状态行全部从它派生,测试可直接断言几何。
func layoutFor(width, height int) altLayout { return altLayout{height: height, width: width} }

// wideBodyLayout 工作态几何(#65):紧凑底栏只占 4 行,其余行归正文。
// 临时状态(长稿/菜单/子框/权限模态)仍可向扩展到 altFooterRows 的上边界,
// 框/模态临时盖住正文尾部,收起时由 transcript 重画还原,不改滚动区。
func wideBodyLayout(width, height int) altLayout {
	l := layoutFor(width, height)
	if b := height - altFooterMin; b > l.regionTop() {
		l.body = b
	}
	return l
}

// usableAlt 判断是否值得切固定布局:太矮就退回 line-mode。
func usableAlt(height int) bool { return height >= altHeaderRows+altFooterRows+6 }

func (l altLayout) regionTop() int { return altHeaderRows + 1 }

// regionBottom 是底栏上限的下边界(9 行预留)。输入框预算仍按它算,
// 保证菜单/模态临时扩展时有 9 行可用(与 fix fd62ecd 的预算口径一致)。
func (l altLayout) regionBottom() int { return l.height - altFooterRows }

// bodyBottom 是滚动区真正下边界:紧凑态用 body 扩进底栏空行,旧几何退回
// regionBottom。transcript 与 DECSTBM 都用它。
func (l altLayout) bodyBottom() int {
	if l.body > l.regionTop() {
		return l.body
	}
	return l.regionBottom()
}

// bodyRows 正文可视行数(规格/测试直接用它报告实测行数)。
func (l altLayout) bodyRows() int { return l.bodyBottom() - l.regionTop() + 1 }

// setup 清屏、归位、设滚动区(header 与 footer 不随输出滚动)。
func (l altLayout) setup() string {
	return fmt.Sprintf("\x1b[2J\x1b[H\x1b[%d;%dr", l.regionTop(), l.bodyBottom())
}

// headerText 固定身份栏:模型/目录始终在屏顶,不再被滚动推出可视区。
func (l altLayout) headerText(model, dir string) string {
	return "minicode · " + model + " · " + dir
}

// at 把光标移到绝对 (row, col),1 基。
func at(row, col int) string { return fmt.Sprintf("\x1b[%d;%dH", row, col) }

// clearRow 清掉指定整行(保留光标在该行首)。
func clearRow(row int) string { return at(row, 1) + "\x1b[2K" }
