// toolview.go — alt-screen 工具实时行(v3)。
//
// 工具开始执行就先落一行(状态字形 = 运行),完成时原地改写同一行;
// Ctrl-O 展开/收起最近一次工具的输出,write/edit 显示统一 diff。
// 只在 alt-screen + 非 plain 主题启用;line-mode / plain / 非 TTY 继续走
// replChrome.ToolCalled 的历史「完成后打印一行」路径,字节不变。
package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
)

const (
	toolDetailMaxLines = 30 // 展开明细上限:再长就截断,不让一次工具刷满屏
	toolSnapshotMax    = 2 << 20
)

// toolView 持有最近一次工具行;读循环的 Ctrl-O 与 agent goroutine 的
// 开始/完成回调都经同一把锁改 transcript。
type toolView struct {
	trans *transcript
	width func() int
	base  string

	mu    sync.Mutex
	cur   *liveTool
	tasks *taskProgressView // #49:子代理嵌套进度块(与工具行共用 tv.mu)
}

// liveTool 是一次工具执行的展示态:id 是块 ID(行号会随折行漂移,#34);
// detailIDs 是 Ctrl-O 展开的明细块,收起时按 ID 删,不碰绝对行号。
type liveTool struct {
	id        blockID
	detailIDs []blockID
	name      string
	input     map[string]any
	preview   string
	output    string
	isErr     bool
	duration  time.Duration // 0 = 运行中
	expanded  bool
	awaiting  bool          // #65:停在权限问询上(等人授权,尚未执行)
	awaitTool string        // #65:挂起的问询属于哪个工具(子代理冒泡上来的是它调的工具,不是 task)
	trans     *transcript   // #65:这条工具行所在的 transcript(布局不在时收口,据此撤块)
	denied    bool          // #65:未执行(人工拒绝 / 权限规则拒绝)
	waited    time.Duration // #65:等用户授权的累计时长(不计入耗时)
	waitStart time.Time     // 本次问询挂起的时刻
	oldText   string        // write/edit:执行前快照,diff 的左侧
	curText   string        // write/edit:执行后内容,diff 的右侧
}

func newToolView(trans *transcript, width func() int, base string) *toolView {
	return &toolView{trans: trans, width: width, base: base, tasks: newTaskProgressView(true)}
}

// SetTaskProgress 设置 [ui].task_progress(#49):false → 不写实时明细。
func (tv *toolView) SetTaskProgress(on bool) {
	if tv == nil || tv.tasks == nil {
		return
	}
	tv.mu.Lock()
	tv.tasks.detail = on
	tv.mu.Unlock()
}

// #49:子代理过程上报入口,全部经 tv.mu 串行后转 taskProgressView。
func (tv *toolView) TaskStart(id int, prompt string) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.enabledLocked() && tv.tasks != nil {
		tv.tasks.startLocked(tv, id, prompt)
	}
}

func (tv *toolView) TaskTurn(id, turn int) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.enabledLocked() && tv.tasks != nil {
		tv.tasks.turnLocked(tv, id, turn)
	}
}

func (tv *toolView) TaskTool(id int, name string, input map[string]any) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.enabledLocked() && tv.tasks != nil {
		tv.tasks.toolLocked(tv, id, name, input)
	}
}

func (tv *toolView) TaskDone(id int, report string, isErr, truncated bool) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.enabledLocked() && tv.tasks != nil {
		tv.tasks.doneLocked(tv, id, report, isErr, truncated)
	}
}

func (tv *toolView) TaskCancel(id int) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.enabledLocked() && tv.tasks != nil {
		tv.tasks.cancelLocked(tv, id)
	}
}

// toolBlockInfo 给全场查看器用的工具块快照(#43):行号会漂,块 ID 不会。
type toolBlockInfo struct {
	ID      blockID
	Name    string
	Details []string // 展开明细(已截断);空 = 无明细
	OldText string   // #50:write/edit 的 diff 两侧,供查看器 d 打开全屏
	NewText string
}

// ToolBlocks 返回当前所有完成工具行的快照(#43):viewer 按 ID 找到工具块,
// 默认收起、Enter/Space 展开。持 tv.mu 取,不暴露内部指针。
func (tv *toolView) ToolBlocks() []toolBlockInfo {
	if tv == nil {
		return nil
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	var out []toolBlockInfo
	// cur 之外还有旧工具行也留在 transcript 里;它们的明细已随 collapseLocked
	// 收起,这里只对 cur 给出可展开明细(与 Ctrl-O 的历史语义一致)。
	if tv.cur != nil && tv.cur.duration != 0 && tv.trans != nil && tv.trans.has(tv.cur.id) {
		out = append(out, toolBlockInfo{
			ID: tv.cur.id, Name: tv.cur.name, Details: tv.detailsLocked(tv.cur),
			OldText: tv.cur.oldText, NewText: tv.cur.curText,
		})
	}
	if tv.tasks != nil { // #49:子代理进度块也能在 Ctrl+O 查看器里展开
		out = append(out, tv.tasks.blocksLocked()...)
	}
	return out
}

// SetTranscript 改窗时整体替换 transcript 快照(#35):nil = 退出固定布局,
// 实时行停走;agent goroutine 的 Start/Finish 都在锁内读,无竞态。
//
// #65:摘掉布局期间问询可能已经落槌、工具可能已经跑完,而这些变化当时画
// 不出来(见 toolview_lifecycle.go 的 redrawLocked)。布局一回来就按工具的
// 最新状态补画一次,不让「等待确认」「运行中」留在屏上撒谎;块已不在新
// transcript 里时(清屏之后)updateBlock 是 no-op。
func (tv *toolView) SetTranscript(trans *transcript) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	tv.trans = trans
	if tv.cur != nil {
		tv.redrawLocked(tv.cur)
	}
	tv.mu.Unlock()
}

// enabled 报告是否该走实时行(固定布局 + 非 plain)。自身加锁:改窗在主
// goroutine 换 transcript,agent goroutine 的 Start/Finish 与它并发。
func (tv *toolView) enabled() bool {
	if tv == nil {
		return false
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	return tv.enabledLocked()
}

// enabledLocked 持锁版:调用方必须已持 tv.mu。
func (tv *toolView) enabledLocked() bool {
	return tv.trans != nil && statusTheme.Name != "plain"
}

// Start 工具开始:收起上一块展开、落一条运行行,缓存 write/edit 旧内容。
// 返回是否真的落了行(false = 调用方走历史路径)。
func (tv *toolView) Start(name string, input map[string]any) bool {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() {
		return false
	}
	tv.collapseLocked()
	// 渲染边界才做 OSC 8 链接化:存进 cur.input 的必须是原始 map(snapshot 的
	// os.Stat、Finish 的 diff 复读都依赖它,转义序列进了数据链 diff 全错)。
	line := statusTheme.RenderToolRunning(name, linkToolInput(input))
	id := tv.trans.addLine(line, tv.termWidth())
	old := ""
	if name == "write_file" || name == "edit_file" {
		old = tv.snapshot(input)
	}
	tv.cur = &liveTool{id: id, name: name, input: input, oldText: old, trans: tv.trans}
	return true
}

// isRunningBlock 报告某块是否仍是「当前正在跑的工具」(#48):commandHooks
// 用它判断迟到的流式刷新是否该跳过(工具已被 Finish 收口则别覆盖最终行)。
func (tv *toolView) isRunningBlock(id blockID) bool {
	if tv == nil {
		return false
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	return tv.cur != nil && tv.cur.id == id && tv.cur.duration == 0
}

// StreamAt 流式改写一条运行中的工具行(#48):显示层回调按块 ID 就地更新,
// 不碰绝对行号。节流由调用方(commandHooks)负责 ≥80ms,这里只管渲染+收口。
func (tv *toolView) StreamAt(id blockID, name string, input map[string]any, chunk string) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() {
		return
	}
	line := statusTheme.RenderToolLine(name, linkToolInput(input), chunk, false, 0)
	line = strings.TrimRight(line, " ·") // 运行行没有耗时,收掉悬空分隔符
	tv.trans.updateBlock(id, line, tv.termWidth())
}

// FinishBackground 后台任务完成时在它自己的块上收口(#48):exit 码入行,
// 成败字形按退出码走;旧的「当前工具」可能已换人,故按块 ID 定点更新。
func (tv *toolView) FinishBackground(id blockID, name string, input map[string]any, text string, exitCode int, elapsed time.Duration) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() {
		return
	}
	d := time.Duration(1) // formatDuration(0) 为空;给 1ns 让完成字形与 "<1ms" 出现
	if elapsed > 0 {
		d = elapsed
	}
	line := statusTheme.RenderToolLine(name, linkToolInput(input), text, exitCode != 0, d)
	tv.trans.updateBlock(id, line, tv.termWidth())
}

// Output 完整工具输出(agent 在 ToolCalled 前喂进来):展开时用全文,
// 不用 60 字预览。
func (tv *toolView) Output(name string, output string) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() {
		return
	}
	if tv.cur != nil && tv.cur.name == name {
		tv.cur.output = output
	}
}

// Finish 工具完成:原地改写运行行(成败字形 + 耗时 + 首行预览),并缓存
// write/edit 的 diff。返回 false = 没有对应运行行,调用方补打历史行。
func (tv *toolView) Finish(name string, input map[string]any, preview string, isErr bool, duration time.Duration) bool {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.cur == nil || tv.cur.name != name || tv.cur.duration != 0 {
		return false
	}
	// #65:耗时只算真正执行的时间——等用户授权的那段不是工具在跑。
	if duration -= tv.cur.waited; duration < 0 {
		duration = 0
	}
	tv.cur.preview, tv.cur.duration = preview, duration
	denied := tv.cur.denied || isDenial(preview) // 未执行:拒绝必须显示失败态,不能伪装成功
	failed := isErr || denied || commandFailed(name, preview)
	tv.cur.isErr, tv.cur.denied = failed, denied
	if failed {
		tv.cur.curText = tv.cur.oldText // 失败/拒绝:文件没变,别给出会误导的 diff
		if denied && strings.HasPrefix(preview, "用户拒绝") {
			tv.cur.output = "" // 拒绝说明已在行内,展开没有更多信息
		}
	} else {
		tv.captureNewLocked(tv.cur)
	}
	if !tv.enabledLocked() {
		// 固定布局不在(比如授权期间缩到 line-mode):完成态已记在 cur 上,由
		// 调用方打历史行。工具开跑时落下的那个块还在原来的 transcript 里,布局
		// 回来会和历史行画成两行——先只从账本里撤掉(不在屏上,不写屏)。
		if c := tv.cur; c.trans != nil {
			c.trans.dropBlock(c.id)
		}
		return false
	}
	tv.trans.updateBlock(tv.cur.id, tv.renderLocked(tv.cur), tv.termWidth())
	return true
}

// Toggle 展开/收起最近一次工具的输出(Ctrl-O)。
func (tv *toolView) Toggle() {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() {
		return
	}
	cur := tv.cur
	if cur == nil || cur.duration == 0 || !tv.trans.has(cur.id) { // 运行中/不存在:没东西可展开
		return
	}
	width := tv.termWidth()
	if cur.expanded {
		tv.trans.removeBlocks(cur.detailIDs)
		cur.expanded, cur.detailIDs = false, nil
	} else {
		lines := tv.detailsLocked(cur)
		if len(lines) == 0 {
			return
		}
		cur.detailIDs = tv.trans.insertBlocksAfter(cur.id, lines)
		cur.expanded = true
	}
	line := tv.renderLocked(cur)
	tv.trans.updateBlock(cur.id, line, width)
	tv.trans.repaint(width)
}

// collapseLocked 新工具开始前收起上一块,避免 transcript 下标漂移。
func (tv *toolView) collapseLocked() {
	cur := tv.cur
	if cur == nil || !cur.expanded {
		return
	}
	tv.trans.removeBlocks(cur.detailIDs)
	cur.expanded, cur.detailIDs = false, nil
	tv.trans.updateBlock(cur.id, tv.renderLocked(cur), tv.termWidth())
	tv.trans.repaint(tv.termWidth())
}

// renderLocked 工具行 = 主题完成行 + 可展开箭头。不再按宽度截断(#34):
// 原文(连同 ▸/▾)整块存下,渲染时按显示宽度折行,超宽也能回看全量。
func (tv *toolView) renderLocked(cur *liveTool) string {
	switch { // #65 生命周期:等待确认 → 执行中 → 完成/失败/未执行
	case cur.awaiting:
		return statusTheme.RenderToolWaiting(cur.name, linkToolInput(cur.input))
	case cur.denied:
		return statusTheme.RenderToolDenied(cur.name, linkToolInput(cur.input), linkifyPaths(cur.preview))
	case cur.duration == 0:
		return statusTheme.RenderToolRunning(cur.name, linkToolInput(cur.input))
	}
	line := statusTheme.RenderToolLine(cur.name, linkToolInput(cur.input), linkifyPaths(cur.preview), cur.isErr, cur.duration) // #46
	if tv.hasDetailsLocked(cur) {
		line = statusTheme.DecorateToolRow(line, cur.expanded)
	}
	return line
}

func (tv *toolView) hasDetailsLocked(cur *liveTool) bool {
	if cur.name == "write_file" || cur.name == "edit_file" {
		return cur.oldText != cur.curText
	}
	return strings.TrimSpace(cur.output) != ""
}

// detailsLocked 展开明细:write/edit 走统一 diff,其余显示完整输出。
func (tv *toolView) detailsLocked(cur *liveTool) []string {
	if cur.name == "write_file" || cur.name == "edit_file" {
		p, _ := cur.input["path"].(string)
		return tv.diffDetails(cur.oldText, cur.curText, p) // #56:按扩展名着色
	}
	if strings.TrimSpace(cur.output) == "" {
		return nil
	}
	return tv.outputDetails(cur.output)
}

func (tv *toolView) diffDetails(oldText, newText, path string) []string {
	// #50:工具块展开与全屏查看器共用同一 diff 渲染(单一实现,两处消费)。
	lines := renderDiff(oldText, newText, false, false, path)
	if len(lines) == 0 {
		return nil
	}
	var out []string
	for i, ln := range lines {
		if len(out) >= toolDetailMaxLines {
			out = append(out, dimStyle().Render("  …"))
			break
		}
		rail := "  └─ "
		if i > 0 {
			rail = "     "
		}
		out = append(out, dimStyle().Render(rail)+ln)
	}
	return out
}

func (tv *toolView) outputDetails(output string) []string {
	raw := ansiStrip(output)
	raw = strings.TrimRight(raw, "\n")
	if raw == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	var out []string
	for i, ln := range lines {
		if len(out) >= toolDetailMaxLines {
			out = append(out, dimStyle().Render("  …"))
			break
		}
		rail := "  └─ "
		if i > 0 {
			rail = "     "
		}
		// 单行超宽交给 repaint 的 fitHead,这里只保留原始文本。
		out = append(out, dimStyle().Render(rail)+ln)
	}
	return out
}

// snapshot 执行前读旧文件(write/edit),超过上限就放弃 diff 预览。
func (tv *toolView) snapshot(input map[string]any) string {
	path := inputPath(input)
	if path == "" {
		return ""
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(tv.base, path)
	}
	info, err := os.Stat(abs)
	if err != nil || info.Size() > toolSnapshotMax {
		return ""
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return ""
	}
	return string(data)
}

// captureNewLocked 取执行后的内容:write 用入参,edit 读回文件(读不到
// 就在旧内容上按 old/new 推演,保证模态/展开仍有预览)。
func (tv *toolView) captureNewLocked(cur *liveTool) {
	switch cur.name {
	case "write_file":
		cur.curText, _ = cur.input["content"].(string)
	case "edit_file":
		path := inputPath(cur.input)
		if path != "" {
			abs := path
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(tv.base, path)
			}
			if data, err := os.ReadFile(abs); err == nil {
				cur.curText = string(data)
				return
			}
		}
		old, _ := cur.input["old_string"].(string)
		newText, _ := cur.input["new_string"].(string)
		replaceAll, _ := cur.input["replace_all"].(bool)
		count := 1
		if replaceAll {
			count = -1
		}
		if old != "" {
			cur.curText = strings.Replace(cur.oldText, old, newText, count)
		}
	}
}

func (tv *toolView) termWidth() int {
	w := 80
	if tv.width != nil {
		if n := tv.width(); n > 0 {
			w = n
		}
	}
	return w - 1 // 与输入框同口径:留一列防 pending-wrap
}

func inputPath(input map[string]any) string {
	p, _ := input["path"].(string)
	return p
}

// dimStyle 与主题的暗级色同源;空色 = 无样式。
func dimStyle() lipgloss.Style {
	if statusTheme.Colors.Dim != "" {
		return fgStyle(statusTheme.Colors.Dim)
	}
	return lipgloss.NewStyle()
}
