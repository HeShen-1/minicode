// toolview.go — alt-screen 工具实时行(v3)。
//
// 工具开始执行就先落一行(状态字形 = 运行),完成时原地改写同一行;
// Ctrl-O 展开/收起最近一次工具的输出,write/edit 显示统一 diff。
// 只在 alt-screen + 非 plain 主题启用;line-mode / plain / 非 TTY 继续走
// replChrome.ToolCalled 的历史「完成后打印一行」路径,字节不变。
// 行的算法住在 internal/tui/toolcard(组件只算行,#88);这里只剩状态机、
// transcript 块推送,文件快照和 diff 组装见 toolview_diff.go(#97)。
package main

import (
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

const (
	// toolDetailMaxLines 是 shell 输出的截断上限:shell.go 的 truncateShellOutput
	// 用它封顶命令输出。工具卡明细的上限随实现迁进了组件(#88,toolcard 的
	// detailMaxLines),两处同值只是沿革,互不引用。
	toolDetailMaxLines = 30

	// #65:查看器要回看本轮所有工具,不能只留 cur。历史按块 ID 存,
	// 但会话可以很长:条数与字节都设上限,淘汰最旧的明细。
	toolHistoryMax     = 64
	toolHistoryBytes   = 8 << 20
	toolHistoryLineMax = 4096 // 单条明细行上限,防一行 minified 内容撑爆预算
)

// toolView 持有最近一次工具行;读循环的 CTRL-O 与 agent goroutine 的
// 开始/完成回调都经同一把锁改 transcript。
type toolView struct {
	trans            *transcript
	width            func() int
	base             string
	inlineDiffLines  int
	commandTailLines int
	groupExploration bool

	mu          sync.Mutex
	cur         *liveTool
	active      *liveTool         // #103:仅当前调用可接回执；cur 仍供查看器和改窗重画。
	tasks       *taskProgressView // #49:子代理嵌套进度块(与工具行共用 tv.mu)
	exploration *explorationRun

	// #65:完成工具的明细快照(按块 ID,先进先出淘汰)。Ctrl-O 全场查看器
	// 回看历史编辑/命令时从这里取,而不是只认 cur。
	history         []toolBlockInfo
	histBytes       int
	generation      uint64
	backgroundBinds map[*commandBind]struct{} // 直到作业退出，历史淘汰后仍需随本代解绑。
}

// liveTool 是一次工具执行的展示态:展示事实(toolcard.State)只在组件包定义
// 一次、由这里持有和改写(#88);id 是块 ID(行号会随折行漂移,#34);
// detailIDs 是 Ctrl-O 展开的明细块,收起时按 ID 删,不碰绝对行号。
type liveTool struct {
	toolcard.State
	id                 blockID
	detailIDs          []blockID
	tail               *commandTail
	inline             *inlineDiffPreview // #98:持久预览随标题块重排,独立于手动明细。
	lineModeCompletion bool               // #98:矮屏完成行尚未写进 transcript,写入后迁移历史 ID。
	exploratory        bool               // #106:已准入的调用跨布局仍接收完整工具回调。
	grouped            bool
	explorationErr     bool
	explorationTitle   string

	// #65:真实执行生命周期(权限问询/拒绝/耗时只算执行)。
	awaitTool string        // 挂起的问询属于哪个工具(子代理冒泡上来的不是 task)
	trans     *transcript   // 这条工具行所在的 transcript(布局不在时收口,据此撤块)
	waited    time.Duration // 等用户授权的累计时长(不计入耗时)
	waitStart time.Time     // 本次问询挂起的时刻
}

// diffReady 报告 write/edit 的两侧快照都可信,可以给出真实 diff。
// 超过 toolSnapshotMax 的文件不会采样旧内容,此时绝不能把 "" 当成
// 空文件——否则一次改一行会被渲染成整文件新增(#65 复核)。
func (t *liveTool) diffReady() bool {
	return t != nil && t.Diff.OldKnown && t.Diff.NewKnown
}

func newToolView(trans *transcript, width func() int, base string) *toolView {
	return &toolView{
		trans: trans, width: width, base: base,
		tasks: newTaskProgressView(true), backgroundBinds: make(map[*commandBind]struct{}),
	}
}

func (tv *toolView) setInlineDiffLines(lines int) {
	tv.mu.Lock()
	tv.inlineDiffLines = lines
	tv.mu.Unlock()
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
	if trans != tv.trans {
		tv.detachExplorationLocked()
	}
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
// PendingLine 当前工具行的渲染文本(只在固定布局 + 非 plain 有值)。
// 供布局把「等待确认」行画到权限模态上方,不动 transcript 账本(#65)。
func (tv *toolView) PendingLine() string {
	if tv == nil {
		return ""
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() || tv.cur == nil {
		return ""
	}
	return toolcard.Title(cardConfig(), tv.cur.State)
}

// 卡片关闭的判定(布局未挂、plain 主题)不动,只是改经适配器读主题——
// 本文件不直接读全局(#88)。
func (tv *toolView) enabledLocked() bool {
	return tv.trans != nil && cardConfig().Theme.Name != "plain"
}

// Start 工具开始:收起上一块展开、落一条运行行,缓存 write/edit 旧内容。
// 返回是否真的落了行(false = 调用方走历史路径)。
func (tv *toolView) Start(name string, input map[string]any) bool {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() {
		tv.active = nil
		return false
	}
	tv.collapseLocked()
	// 渲染边界才做 OSC 8 链接化:存进 cur.Input 的必须是原始 map(snapshot 的
	// os.Stat、Finish 的 diff 复读都依赖它,转义序列进了数据链 diff 全错)。
	line := toolcard.Title(cardConfig(), toolcard.State{Name: name, Input: input})
	tv.cur = &liveTool{
		State: toolcard.State{Name: name, Input: input,
			Diff: toolcard.Diff{Path: inputPath(input)}},
		trans: tv.trans,
	}
	tv.active = tv.cur
	if !tv.startExplorationLocked(tv.cur, line) {
		tv.cur.id = tv.trans.addLine(line, tv.termWidth())
	}
	if name == "write_file" || name == "edit_file" {
		tv.cur.Diff.Old, tv.cur.Diff.OldKnown = tv.snapshot(input)
	}
	return true
}

// Output 完整工具输出(agent 在 ToolCalled 前喂进来):展开时用全文,
// 不用 60 字预览。
func (tv *toolView) Output(name string, output string) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if cur := tv.active; cur != nil && cur.Name == name && (tv.enabledLocked() || cur.CommandTail || cur.exploratory) {
		cur.Output = output
	}
}

// Finish 工具完成:原地改写运行行(成败字形 + 耗时 + 首行预览),并缓存
// write/edit 的 diff。返回 false = 没有对应运行行,调用方补打历史行。
func (tv *toolView) Finish(name string, input map[string]any, preview string, isErr bool, duration time.Duration) bool {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	cur := tv.active
	if cur == nil || cur.Name != name {
		return false
	}
	tv.active = nil
	if cur.Duration != 0 {
		return false
	}
	if !cur.CommandTail && cur.tail != nil {
		cur.tail.discardBuffer() // cmd.Start 失败，释放启动前的观察口。
		cur.tail = nil
	}
	// #65:耗时只算真正执行的时间——等用户授权的那段不是工具在跑。
	if duration -= cur.waited; duration < 0 {
		duration = 0
	}
	// 完成即终结任何挂起的问询状态:并发下 PermissionAsked 可能落在
	// PermissionResolved 之后、Finish 之前,不在这里清掉就会永远停在
	// 「等待确认」(#65 并发不变量)。
	cur.Awaiting, cur.waitStart = false, time.Time{}
	cur.Preview, cur.Duration = preview, duration
	cur.explorationErr = isErr || cur.Denied
	// #106:探索工具成功时，预览是原始结果，碰巧以拒绝文案开头也须保留明细。
	denied := cur.Denied || ((!cur.exploratory || isErr) && isDenial(preview))
	failed := isErr || denied || commandFailed(name, preview)
	cur.IsErr, cur.Denied = failed, denied
	if denied && strings.HasPrefix(preview, "用户拒绝") {
		cur.Output = "" // 拒绝说明已在行内,展开没有更多信息
	}
	// #65:明细在完成这一刻定稿(编辑的快照就是当时那份),历史与 Ctrl-O
	// 共用同一份;只有真的有明细才挂箭头/进历史。即使布局不在也要记账,
	// 之后回看才不会少一条。
	cfg := cardConfig()
	if cur.CommandTail {
		tv.finishTailLocked(cur)
		if tv.trans == cur.trans {
			return true
		}
		cur.trans.replaceToolBody(cur.id, "", nil, nil, 0, false)
		cur.trans.dropBlock(cur.id)
		cur.lineModeCompletion = true
		return false
	}
	tv.finishDiffLocked(cur, cfg)
	details := toolcard.Details(cfg, cur.State)
	base := toolcard.DoneLine(cfg, cur.State)
	tv.rememberLocked(cur, base, details)
	if tv.finishExplorationLocked(cur, base) {
		return true
	}
	if !tv.enabledLocked() {
		// 固定布局不在(比如授权期间缩到 line-mode):完成态已记在 cur/history,
		// 由调用方打历史行。开跑时落下的块还在旧 transcript 里,布局回来会和
		// 历史行画成两行——只从账本撤掉(不在屏上,不写屏)。
		if cur.trans != nil {
			cur.trans.dropBlock(cur.id)
			cur.lineModeCompletion = true
		}
		return false
	}
	// 完成行统一走组件的 Title:生命周期态(等待/拒绝/未执行)由它选字形与
	// 配色,避免把「拒绝」按完成态画成带耗时的成功行(#65 状态支)。
	title := toolcard.Title(cfg, cur.State)
	if cur.inline != nil {
		tv.trans.replaceToolBody(cur.id, title, nil, cur.inline, tv.termWidth(), true)
	} else {
		tv.trans.updateBlock(cur.id, title, tv.termWidth())
	}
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
	if cur != nil && cur.CommandTail && cur.trans == tv.trans {
		tv.toggleTailLocked(cur)
		return
	}
	if cur == nil || cur.grouped || cur.Duration == 0 || !tv.trans.has(cur.id) { // 运行中/不存在:没东西可展开
		return
	}
	width := tv.termWidth()
	cfg := cardConfig()
	if cur.diffReady() {
		tv.toggleDiffDetailsLocked(cur, cfg, width)
		return
	}
	if cur.Expanded {
		tv.trans.removeBlocks(cur.detailIDs)
		cur.Expanded, cur.detailIDs = false, nil
	} else {
		lines := toolcard.Details(cfg, cur.State)
		if len(lines) == 0 {
			return
		}
		cur.detailIDs = tv.trans.insertBlocksAfter(cur.id, lines)
		cur.Expanded = true
	}
	line := toolcard.Title(cfg, cur.State)
	tv.trans.updateBlock(cur.id, line, width)
	tv.trans.repaint(width)
}

// collapseLocked 新工具开始前收起上一块,避免 transcript 下标漂移。
func (tv *toolView) collapseLocked() {
	cur := tv.cur
	if cur == nil || !cur.Expanded {
		return
	}
	if cur.CommandTail {
		tv.toggleTailLocked(cur)
		return
	}
	if cur.diffReady() {
		tv.toggleDiffDetailsLocked(cur, cardConfig(), tv.termWidth())
		return
	}
	tv.trans.removeBlocks(cur.detailIDs)
	cur.Expanded, cur.detailIDs = false, nil
	tv.trans.updateBlock(cur.id, toolcard.Title(cardConfig(), cur.State), tv.termWidth())
	tv.trans.repaint(tv.termWidth())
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
