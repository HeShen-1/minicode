// repl_screen.go — 固定布局装配、改窗重排与全屏查看器返回(#35/#37/#38)。
//
// main.go 只留 REPL 主循环;几何、alt 进出、transcript 视图与「当前出口」
// 都收在这个对象里。跨 goroutine 的读者(agent / task / 读循环)只拿
// layoutState 的快照,resize 由主 goroutine 整体替换指针——不原地改字段。
package main

import (
	"fmt"
	"io"
	"sync"

	"github.com/HeShen-1/minicode/internal/theme"
)

// layoutState 是当前输出目标(transcript 或屏幕)的并发安全快照。transcript
// 一旦创建就不再替换:line-mode 期间也继续记账,窗口长高后能完整重放(#35)。
type layoutState struct {
	mu       sync.RWMutex
	trans    *transcript
	fallback io.Writer
}

func newLayoutState(fallback io.Writer) *layoutState {
	return &layoutState{fallback: fallback}
}

func (l *layoutState) set(trans *transcript) {
	l.mu.Lock()
	l.trans = trans
	l.mu.Unlock()
}

// writer 当前输出去向:有 transcript 就经它(自带块锁,且记录原文),
// 否则直写屏幕。
func (l *layoutState) writer() io.Writer {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.trans != nil {
		return l.trans.writer()
	}
	return l.fallback
}

// replScreen 固定布局的装配与改窗状态。字段只由主 goroutine 写;publish
// 把快照发布给其他 goroutine,并同步输入框/工具行自己的锁。
type replScreen struct {
	scr   *screen
	src   *lineSource
	bx    *inputBox
	tool  *toolView
	state *layoutState

	header           func() string // 固定身份栏文本(模型/主题热切后跟随)
	onResize         func()        // 改窗时同步刷新依赖宽度的状态快照（如底栏文本）
	alt              *altLayout
	trans            *transcript
	inlineDiffLines  int
	commandTailLines int
	groupExploration bool

	banner func(theme.BannerInfo) []string // 横幅行(#93 宿主分派);nil = 主题层直出
}

// bannerLines 横幅行:有分派闭包走它(card 主题 + TTY = 欢迎卡),否则退回主题层
// (测试直接构造 replScreen,不装配闭包)。
func (r *replScreen) bannerLines(info theme.BannerInfo) []string {
	if r.banner != nil {
		return r.banner(info)
	}
	return statusTheme.BannerLines(info)
}

func newReplScreen(scr *screen, src *lineSource) *replScreen {
	return &replScreen{scr: scr, src: src, state: newLayoutState(scr.writer())}
}

// start 进行启动装配:够高且有输入框才进 alt-screen;矮屏保持 line-mode,
// 但仍建 transcript——line-mode 的输出也记块,窗口长高后可重放。
func (r *replScreen) start() {
	if r.tool != nil {
		r.tool.commandTailLines = r.commandTailLines
		r.tool.groupExploration = r.groupExploration
		r.tool.setInlineDiffLines(r.inlineDiffLines)
	}
	if r.bx == nil {
		r.publish()
		return
	}
	if usableAlt(r.src.Height()) {
		alt := wideBodyLayout(r.src.Width(), r.src.Height())
		r.alt = &alt
		r.trans = newTranscript(r.scr.writer(), alt.regionTop(), alt.bodyBottom())
	} else {
		h := r.src.Height()
		if h < 1 {
			h = 1
		}
		r.trans = newTranscript(r.scr.writer(), 1, h)
	}
	r.trans.SetFrame(r.scr)
	r.publish()
	if r.alt != nil {
		r.scr.EnterAlt(r.alt.regionTop(), r.alt.bodyBottom())
		fmt.Fprint(r.scr.writer(), at(r.alt.regionTop(), 1))
		r.drawHeader()
	}
}

// inAlt 报告 REPL 当前是否在固定布局(工具行/转轮据此选渲染路径)。
func (r *replScreen) inAlt() bool { return r.alt != nil && r.trans != nil }

// drawHeader 重画第 1 行身份栏(header 闭包为空时 no-op)。
func (r *replScreen) drawHeader() {
	if r.header == nil {
		return
	}
	if text := r.header(); text != "" {
		fmt.Fprint(r.scr.writer(), at(1, 1)+"\x1b[2K"+text+"\n")
	}
}

// publish 把当前布局同时发布给所有读者(跨 goroutine 快照 + 输入框/工具行)。
//
// 鼠标追踪也在这里发布(#68):publish 是每次布局落定的唯一收口(start /
// resize 两个方向 / leaveAlt),所以「固定布局开、行模式不开」只写在这一处;
// 协议只发鼠标那一段的差量,重复 publish 不重复写字节。非 TTY 时 proto 为 nil。
// 全屏面板开着时由 screen 保持开启(面板从行模式打开也要滚轮),见 screen.mouseForLayout。
func (r *replScreen) publish() {
	r.scr.mouseForLayout(r.alt != nil)
	// #65:工作态顶栏已显示目录/模型,底栏状态行不再重复这两段。
	// 只在 TTY + alt 置位,line-mode / 管道零字节变化。
	SetIdentityInHeader(r.alt != nil)
	if r.trans != nil { // #65:固定布局下追加按账本定位,line-mode 沿光标
		r.trans.setAnchored(r.alt != nil)
	}
	if r.tool != nil {
		var trans *transcript
		if r.alt != nil {
			trans = r.trans
		}
		// 先补画工具行:SetTranscript 会 repaint 滚动区,若排在权限模态之后
		// 会把紧凑底栏里模态的顶行覆盖掉(#65 布局 + 状态组合)。
		r.tool.SetTranscript(trans)
	}
	if r.bx != nil {
		vis := r.src.Height()
		if r.alt != nil {
			vis = altFooterRows - 2 // 菜单/子框预算压到底部保留区内
		}
		// SetLayout 最后画:挂着的权限问询会在布局回来时重画模态。
		r.bx.SetLayout(r.alt, r.trans, vis)
	}
	// 模态占住底栏上方几行时,把挂起的「等待确认」工具行挪到模态上方一行,
	// 否则最后一条工具行会被模态盖住(#65 组合)。
	if r.bx != nil && r.tool != nil {
		if top := r.bx.PermissionTopRow(); top > 0 {
			if line := r.tool.PendingLine(); line != "" {
				fmt.Fprint(r.scr.writer(), clearRow(top-1)+at(top-1, 1)+line)
			}
		}
	}
	r.state.set(r.trans)
}

// out 是 agent.Out / task.Out / spinner 的动态出口(#38):持有它的一方
// 不需要在改窗后重建,写自然落到当前 transcript 或屏幕。
func (r *replScreen) out() io.Writer { return r.state.writer() }

// dynamicOut 供跨 goroutine 长期持有的出口:每次 Write 都重新解析。
func (r *replScreen) dynamicOut() io.Writer { return dynamicWriter{get: r.out} }

// resize 是改窗后的唯一重排入口(#35):几何 → 滚动区 → header →
// transcript 按新宽重折 → 输入框/状态行重排。只在主 goroutine 调。
func (r *replScreen) resize() {
	if !r.src.IsTTY() || r.bx == nil {
		return
	}
	w, h := r.src.Width(), r.src.Height()
	if w <= 0 || h <= 0 {
		return // 探测失败:保留旧几何,不 panic 不退出
	}
	if r.alt == nil { // 之前缩到 line-mode:重新进固定布局并重放旧内容
		if !usableAlt(h) {
			if r.onResize != nil {
				r.onResize()
			}
			return
		}
		next := wideBodyLayout(w, h)
		if r.bx != nil {
			r.bx.ResetBodyBottom(next.regionTop(), next.bodyBottom())
		}
		r.alt = &next
		if r.trans == nil {
			r.trans = newTranscript(r.scr.writer(), next.regionTop(), next.bodyBottom())
			r.trans.SetFrame(r.scr)
		}
		r.trans.reflow(w, next.regionTop(), next.bodyBottom())
		r.scr.BeginFrame()
		r.scr.EnterAlt(next.regionTop(), next.bodyBottom())
		fmt.Fprint(r.scr.writer(), next.setup())
		fmt.Fprint(r.scr.writer(), at(next.regionTop(), 1))
		r.drawHeader()
		r.trans.repaint(w)
		// publish 会经 SetTranscript 补画工具行、经 SetLayout 重画挂起的权限
		// 模态:必须在几何/滚动区与正文重画都就位之后、同一帧里最后画,
		// 否则旧几何的补画会漏到 region 之前,模态也会被正文覆盖(#65)。
		r.publish()
		if r.onResize != nil { // publish 已同步 identityInHeader，再按新宽重算底栏
			r.onResize()
		}
		r.scr.EndFrame()
		r.src.ReDrawCurrent()
		return
	}
	next := wideBodyLayout(w, h)
	if r.bx != nil {
		r.bx.ResetBodyBottom(next.regionTop(), next.bodyBottom())
	}
	if !usableAlt(next.height) { // 太矮:安全退回 line-mode,transcript 保留可重放
		r.scr.ExitAlt()
		r.alt = nil
		r.publish()
		if r.onResize != nil {
			r.onResize()
		}
		r.src.ReDrawCurrent()
		return
	}
	r.alt = &next // 换新指针,不原地改字段:其他 goroutine 可能持有旧快照
	if r.trans != nil {
		r.trans.reflow(w, next.regionTop(), next.bodyBottom())
	}
	r.scr.BeginFrame()
	// 更新查看器退出后要恢复的滚动区几何(EnterAlt 在 alt 内幂等,不写字节)。
	r.scr.EnterAlt(next.regionTop(), next.bodyBottom())
	fmt.Fprint(r.scr.writer(), next.setup())
	r.drawHeader()
	if r.trans != nil {
		r.trans.repaint(w) // 保留回看锚点,不跳底
	}
	// publish 最后画:SetTranscript 补工具行、SetLayout 重画挂起的模态,
	// 排在正文 repaint 之后才不会被正文抹掉(#65 R3b)。
	r.publish()
	if r.onResize != nil {
		r.onResize()
	}
	// alt→alt 缩放时模态仍在场但 SetLayout 的形态没变,不会重画;显式补一次,
	// 否则问询还挂着而命令/标题/选择全被清掉(#65 R3b)。
	r.src.RefreshPermission()
	r.scr.EndFrame()
	r.src.ReDrawCurrent() // 输入框按新宽/新高度重画(缓冲/光标不变)
}

// staleSize 报告固定布局的几何是否已落后于终端(#65):全场 transcript 查看器
// 开着时它自己消费了改窗通知,主循环的 resized 分支不会再触发,退出后靠这里
// 发现。不在固定布局或尺寸探测失败时为 false(交给常规路径)。
func (r *replScreen) staleSize() bool {
	if r.alt == nil {
		return false
	}
	w, h, err := r.src.Size()
	return err == nil && (w != r.alt.width || h != r.alt.height)
}

// resumeViewer 全屏查看器关闭后重绘 REPL:EndFullscreen 已清屏并重设滚动区,
// 这里补身份栏/滚动区/输入框。
//
// 查看器开着时改过窗就先重排(#65):全屏期间 REPL 的几何还是旧的,直接补画
// 会在新尺寸的屏幕上画出旧布局(滚动区、输入框位置都不对)。别的全屏面板
// 没有消费通知,通知还挂在通道里,这里取走后主循环的 resized 分支不会再
// 重复一次。resize() 提前返回的路径(尺寸探测失败等)由下面的补画兜底。
func (r *replScreen) resumeViewer() {
	if !r.src.IsTTY() {
		return
	}
	if r.src.TakeResize() || r.staleSize() {
		r.resize()
	}
	if r.alt != nil && r.bx != nil {
		// EndFullscreen 重发了 DECSTBM:先把账本底边同步回完整几何,再按
		// 当前视图重画正文。控件已在查看器里消失时也不会停在收缩底边(#65 N3)。
		r.bx.ResetBodyBottom(r.alt.regionTop(), r.alt.bodyBottom())
	}
	if r.alt != nil && r.trans != nil {
		r.drawHeader()
		fmt.Fprint(r.scr.writer(), at(r.alt.regionTop(), 1))
		r.trans.repaint(r.src.Width())
	}
	r.src.ReDrawCurrent()
}

// leaveAlt #43:[ 把全文灌回原生 scrollback 后,会话转 line-mode 继续。
// ?1049l 已由查看器写出,这里只同步状态并把输出出口切回屏幕(fallback)。
func (r *replScreen) leaveAlt() {
	if !r.src.IsTTY() {
		return
	}
	r.scr.ForceExitAlt()
	r.alt = nil
	if r.trans != nil { // 还有人持着它的 writer(本轮出口快照):此后沿光标写
		r.trans.setAnchored(false)
	}
	r.trans = nil
	if r.tool != nil {
		r.tool.SetTranscript(nil)
		r.tool.ResetHistory() // 转 line-mode 后旧块不再可回看
	}
	r.state.set(nil)
	r.publish()
}

// redraw #41 Ctrl-L:整屏重画但不丢状态——header、滚动区当前视图(保留回看
// 锚点)、输入框(缓冲/光标/草稿)、状态行全部从真值重绘。与 resize 的区别是
// 几何不变,所以只重画不重排;回看中 repaint 保留 offset,不会跳回底部。
func (r *replScreen) redraw() {
	if !r.src.IsTTY() {
		return
	}
	r.scr.BeginFrame()
	defer r.scr.EndFrame()
	if r.alt != nil && r.trans != nil {
		// 清屏归位并重置滚动区(header/footer 不随输出滚)。
		fmt.Fprint(r.scr.writer(), r.alt.setup()+at(r.alt.regionTop(), 1))
		// setup() 重发了 DECSTBM:先让账本底边跟随,再重画正文——控件若已在
		// 此时消失,drawAlt 不会再补 reflow(#65 N3)。
		if r.bx != nil {
			r.bx.ResetBodyBottom(r.alt.regionTop(), r.alt.bodyBottom())
		}
		r.drawHeader()
		r.trans.repaint(r.src.Width())
	} else {
		// line-mode 没有固定滚动区:整屏清空后把输入提示接回来(transcript 数据仍在)。
		fmt.Fprint(r.scr.writer(), "\x1b[2J\x1b[H")
	}
	r.src.ReDrawCurrent()
}

// reprintTheme 主题热切后清屏重印横幅(#33 反馈):alt 下只清滚动区并重建
// header/滚动区,line-mode 清整屏。
func (r *replScreen) reprintTheme(info theme.BannerInfo) {
	if !r.src.IsTTY() {
		return
	}
	if r.alt != nil {
		r.scr.BeginFrame()
		fmt.Fprint(r.scr.writer(), r.alt.setup()+at(r.alt.regionTop(), 1))
		if r.bx != nil {
			r.bx.ResetBodyBottom(r.alt.regionTop(), r.alt.bodyBottom()) // setup() 重发了 DECSTBM
		}
		r.drawHeader()
		if r.trans != nil {
			r.trans.reset()
		}
		if r.tool != nil {
			r.tool.ResetHistory() // transcript 已重建,旧工具明细一并丢弃
		}
		if r.trans != nil {
			banner := r.bannerLines(info)
			r.trans.writeLines(banner)
			if r.bx != nil {
				r.bx.SetBanner(r.trans.lastIDs(len(banner))) // 重印后下一问仍要收起字标(#65 R5)
			}
		} else {
			writeBannerLines(r.scr.writer(), r.bannerLines(info))
		}
		r.scr.EndFrame()
		return
	}
	fmt.Fprint(r.scr.writer(), "\x1b[2J\x1b[H")
	if r.trans != nil {
		r.trans.reset()
		if r.tool != nil {
			r.tool.ResetHistory()
		}
		banner := r.bannerLines(info)
		r.trans.writeLines(banner)
		if r.bx != nil {
			r.bx.SetBanner(r.trans.lastIDs(len(banner))) // line-mode 重印也一样
		}
	} else {
		writeBannerLines(r.scr.writer(), r.bannerLines(info))
	}
}
