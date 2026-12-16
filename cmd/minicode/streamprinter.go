// streamprinter.go — REPL 的打字机渲染口(#23 + 实机反馈「markdown 未渲染」)。
//
// TTY 路径按段落缓冲,整段经 mdrender 渲染后落屏(标题/列表/行内码有形态,
// 又不重排已流出屏幕的行——行式终端收不回);管道路径原文直通,逐字节
// 保持历史行为。thinking 一段只渲染一次暗色占位行,内容不展开。
//
// #65 流式首段:固定布局(alt-screen + transcript)下段落可以原地重画,
// 不必等到空行才落屏——首段文字一到就开画,之后按帧原地长(40ms 合并一次),
// 段落边界上原地定稿。此前长段落要等整段结束才出现,模型逐词输出的这几秒
// 里界面像空闲(issue #65)。定稿走同一段渲染,最终账本与逐段落屏逐行相同:
// 中断、失败都由 Flush 原地收口,不丢字也不重复。line-mode 收不回已写出的行,
// 保持逐段落屏,改由转轮「生成中…」顶住空档。
package main

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/mdrender"
	"github.com/HeShen-1/minicode/internal/theme"
)

// streamPaintInterval 流式段落两次原地重画的最小间隔:行到即攒,合并成一帧。
const streamPaintInterval = 40 * time.Millisecond

type streamPrinter struct {
	w         io.Writer
	wroteText bool            // 本轮是否已流出正文(REPL 据此决定状态文案前是否补换行)
	inThink   bool            // 当前思考段占位是否已渲染(每段一次,正文到来复位)
	tty       bool            // TTY:段落缓冲 + markdown 渲染;管道:直通
	th        theme.Theme     // 本轮主题快照(热切在下一轮生效)
	pend      []string        // 已完整的段落行
	cur       strings.Builder // 当前未完行
	inFence   bool            // 围栏码块内:空行是内容不是段落边界
	busy      *busySpinner    // 首段内容到来时收掉"思考中"转轮(可 nil:管道/测试)
	rich      bool            // alt-screen + 非 plain:工具批次后与正文之间留空行
	flow      *turnFlow       // 与工具行共享的回合流状态(可 nil)

	// #65 流式首段(仅固定布局)。mu 把 agent goroutine 的增量与定时器的重画
	// 串行化:pend/cur 的读写、开画/重画/定稿都在锁内。
	mu         sync.Mutex
	trans      *transcript // nil = line-mode:段落整段落屏,不原地重画
	fixed      func() bool // 仍在固定布局?(改窗缩到 line-mode 后停画)
	width      func() int  // 终端宽探测
	live       *livePara   // 正在原地重画的段落;nil = 当前没有开画的段
	hasThink   bool        // 固定布局下是否存在待收口的「思考中…」块（blockID 可为 0）
	thinkID    blockID     // 固定布局下的「思考中…」块 ID：正文到来或 Flush 时原地收口为耗时
	thinkStart time.Time   // 思考起始时刻
	tick       *time.Timer // 节流:到点把攒下的增量画出去
	dirty      bool        // 上次重画之后又有增量
	painted    time.Time   // 上次重画时刻
}

// livePara 一个正在流式重画的段落:first 起连续 n 个块。
type livePara struct {
	first blockID
	n     int
}

// turnFlow 记录同一回合里「工具行之后还没出现过正文」,供 streamPrinter
// 在正文/思考行前补分块空行。ToolStarted/ToolCalled 与流式打印都在 agent
// 同一条流式 goroutine 里串行调用,标志只做一次性分块判断。
type turnFlow struct {
	toolSinceText bool
}

func (p *streamPrinter) gapAfterTools() {
	if !p.rich || p.flow == nil || !p.flow.toolSinceText {
		return
	}
	p.flow.toolSinceText = false
	fmt.Fprintln(p.w)
}

func (p *streamPrinter) stopBusy() {
	if p.busy != nil {
		p.busy.Stop()
	}
}

func (p *streamPrinter) TextDelta(s string) {
	p.wroteText = true
	p.inThink = false
	if !p.tty {
		fmt.Fprint(p.w, s)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.settleThinkingLocked()
	p.gapAfterTools() // 工具批次结束后的第一段正文另起一块(富主题)
	p.cur.WriteString(s)
	for {
		str := p.cur.String()
		nl := strings.IndexByte(str, '\n')
		if nl < 0 {
			break
		}
		line := str[:nl]
		p.cur.Reset()
		p.cur.WriteString(str[nl+1:])
		p.lineDone(line)
	}
	p.touchLocked() // #65:首段文字一到就可见
}

// lineDone 一行到齐:码块内累积;空行冲段落;其余入段落缓冲。
func (p *streamPrinter) lineDone(line string) {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "```") {
		p.inFence = !p.inFence
		p.pend = append(p.pend, line)
		return
	}
	if p.inFence || trimmed != "" {
		p.pend = append(p.pend, line)
		return
	}
	p.flushParaLocked()
}

// renderWidth 返回当前终端宽（未注入探测钩子时返回 0 = 不限宽）。
func (p *streamPrinter) renderWidth() int {
	if p.width != nil {
		if w := p.width(); w > 0 {
			return w
		}
	}
	return 0
}

// flushPara 把缓冲中的整段渲染落屏(空缓冲 = no-op)。
func (p *streamPrinter) flushParaLocked() {
	if len(p.pend) == 0 {
		return
	}
	block := strings.Join(p.pend, "\n")
	p.pend = nil
	p.emitLocked(mdrender.RenderWidth(block, p.th, p.renderWidth()))
}

// Flush 收尾:流完/中断后冲出未完的段与半行。幂等;管道路径恒 no-op。
func (p *streamPrinter) Flush() {
	if !p.tty {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.settleThinkingLocked()
	p.leaveFixedLocked()
	if rest := p.cur.String(); rest != "" {
		// 末行不带尾部 \n 时（如回答以表格末行收尾），先并入当前段再整体渲染，
		// 否则表格最后一行会被拆成孤立纯文本 `| ... |`。
		p.cur.Reset()
		p.pend = append(p.pend, rest)
	}
	p.flushParaLocked()
	p.cancelTickLocked()
}

func (p *streamPrinter) ThinkingDelta(string) {
	p.stopBusy()
	if p.inThink {
		return
	}
	p.inThink = true
	p.gapAfterTools() // 工具结果后的思考行也另起一块
	if p.tty && p.rich {
		p.mu.Lock()
		p.leaveFixedLocked()
		if p.trans != nil {
			p.thinkID = p.trans.addLine(p.th.RenderThinking(), p.width())
			p.hasThink = true
			p.thinkStart = time.Now()
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
	}
	fmt.Fprint(p.w, p.th.RenderThinking()+"\n")
}

// settleThinkingLocked 正文开始或回合结束时，把「✦ 思考中…」原地收口为耗时，避免完成态残留进行时文案。
func (p *streamPrinter) settleThinkingLocked() {
	if !p.hasThink || p.trans == nil {
		return
	}
	d := time.Since(p.thinkStart)
	label := fmt.Sprintf("  ✦ 思考 %.1fs", d.Seconds())
	if d < 100*time.Millisecond {
		label = "  ✦ 思考 <0.1s"
	}
	p.trans.updateBlock(p.thinkID, p.th.RenderWhisper(label), p.width())
	p.hasThink = false
	p.thinkID = 0
}

// ---- 流式首段(#65):以下方法调用方持 p.mu ----

// leaveFixedLocked 固定布局已经不在(改窗缩到 line-mode):停画。开画的半段
// 只从账本里撤掉、不动屏——没画完的文字还在 pend/cur 里,收尾时整段重新输出。
func (p *streamPrinter) leaveFixedLocked() {
	if p.trans == nil || p.fixed() {
		return
	}
	if p.live != nil {
		p.trans.streamDrop(p.live.first, p.live.n)
		p.live = nil
	}
	p.trans = nil
}

// chunkLocked 当前缓冲的全文:已完整的行 + 未完的半行。
func (p *streamPrinter) chunkLocked() string {
	s := strings.Join(p.pend, "\n")
	if rest := p.cur.String(); rest != "" {
		if s != "" {
			s += "\n"
		}
		s += rest
	}
	return s
}

// touchLocked 增量到齐后同步屏幕:首段立即开画,之后按帧合并。
func (p *streamPrinter) touchLocked() {
	p.leaveFixedLocked()
	if p.trans == nil { // line-mode:整段到齐才落屏,转轮改「生成中…」顶住
		p.busy.Generating()
		return
	}
	p.stopBusy()
	rows := splitRows(mdrender.RenderWidth(p.chunkLocked(), p.th, p.renderWidth()))
	if p.live == nil {
		if len(rows) == 0 { // 还没有可见内容(例如刚开了一个围栏)
			return
		}
		first, n := p.trans.streamStart(rows, p.width())
		p.live = &livePara{first: first, n: n}
		p.painted, p.dirty = time.Now(), false
		return
	}
	p.dirty = true
	if wait := streamPaintInterval - time.Since(p.painted); wait > 0 {
		if p.tick == nil {
			p.tick = time.AfterFunc(wait, p.tickPaint)
		}
		return
	}
	p.paintLocked()
}

// tickPaint 节流到点:把攒下的增量画出去(定时器 goroutine)。
func (p *streamPrinter) tickPaint() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tick = nil
	if p.live == nil || !p.dirty {
		return
	}
	p.paintLocked()
}

func (p *streamPrinter) paintLocked() {
	p.cancelTickLocked()
	p.live.first, p.live.n = p.trans.streamRewrite(p.live.first, p.live.n,
		splitRows(mdrender.RenderWidth(p.chunkLocked(), p.th, p.renderWidth())), p.width())
	if p.live.n == 0 { // 段落暂时没有可见行(例如刚开了一个围栏):下次重新开段
		p.live = nil
	}
	p.dirty, p.painted = false, time.Now()
}

// emitLocked 一段定稿:开画过的段原地收口(不另起一行),没开画的照常追加。
func (p *streamPrinter) emitLocked(text string) {
	p.leaveFixedLocked()
	p.cancelTickLocked()
	if p.live != nil {
		p.trans.streamRewrite(p.live.first, p.live.n, splitRows(text), p.width())
		p.live = nil
		if text != "" {
			return
		}
		// 渲染结果为空(只有未闭合的围栏):整段落屏会写出一行空行,照做,
		// 最终账本才与它逐行相同。
	}
	if p.trans == nil {
		p.stopBusy() // line-mode:转轮让位给正文
	}
	fmt.Fprintln(p.w, text)
}

func (p *streamPrinter) cancelTickLocked() {
	if p.tick != nil {
		p.tick.Stop()
		p.tick = nil
	}
}

// splitRows 把渲染结果拆成逐行块(空串 = 没有可见行)。
func splitRows(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// progressOut 是 agent.Out 的出口(#65):进度输出(回合分隔、压缩提示)落屏前
// 先把流式正文冲出。agent 在一段正文之后先写一个换行再进工具循环,不冲出
// 的话「我先读一下文件」还留在段缓冲里,等下一问才排到工具行后面。
type progressOut struct {
	chrome *replChrome
	get    func() io.Writer
}

func (w progressOut) Write(p []byte) (int, error) {
	w.chrome.flushText()
	return w.get().Write(p)
}
