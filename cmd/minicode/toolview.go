// toolview.go — alt-screen 工具实时行(v3)。
//
// 工具开始执行就先落一行(状态字形 = 运行),完成时原地改写同一行;
// Ctrl-O 展开/收起最近一次工具的输出,write/edit 显示统一 diff。
// 只在 alt-screen + 非 plain 主题启用;line-mode / plain / 非 TTY 继续走
// replChrome.ToolCalled 的历史「完成后打印一行」路径,字节不变。
// 行的算法住在 internal/tui/toolcard(组件只算行,#88);这里只剩状态机、
// transcript 块推送与文件快照,构行一律经 cardConfig 适配器交给组件。
package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/textcut"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

const (
	// toolDetailMaxLines 与 toolcard 的明细上限同值:实现随明细迁进组件
	// (#88),宿主侧只剩既有测试按同一口径断言截断。
	toolDetailMaxLines = 30
	toolSnapshotMax    = 2 << 20

	// #65:查看器要回看本轮所有工具,不能只留 cur。历史按块 ID 存,
	// 但会话可以很长:条数与字节都设上限,淘汰最旧的明细。
	toolHistoryMax      = 64
	toolHistoryBytes    = 8 << 20
	toolHistorySnapshot = 512 << 10 // 单条历史快照(old+new)上限,超了只留明细
	toolHistoryLineMax  = 4096      // 单条明细行上限,防一行 minified 内容撑爆预算
)

// toolView 持有最近一次工具行;读循环的 CTRL-O 与 agent goroutine 的
// 开始/完成回调都经同一把锁改 transcript。
type toolView struct {
	trans *transcript
	width func() int
	base  string

	mu    sync.Mutex
	cur   *liveTool
	tasks *taskProgressView // #49:子代理嵌套进度块(与工具行共用 tv.mu)

	// #65:完成工具的明细快照(按块 ID,先进先出淘汰)。Ctrl-O 全场查看器
	// 回看历史编辑/命令时从这里取,而不是只认 cur。
	history   []toolBlockInfo
	histBytes int
}

// liveTool 是一次工具执行的展示态:展示事实(toolcard.State)只在组件包定义
// 一次、由这里持有和改写(#88);id 是块 ID(行号会随折行漂移,#34);
// detailIDs 是 Ctrl-O 展开的明细块,收起时按 ID 删,不碰绝对行号。
type liveTool struct {
	toolcard.State
	id        blockID
	detailIDs []blockID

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
	Path    string // #65:diff 查看器按扩展名着色
	base    string // 不加展开箭头的完成行;淘汰时用它收回行尾箭头
	size    int    // 本条在历史预算里的近似字节数

	// #65 复核:DiffAvailable 才允许 d 打开全屏 diff;DiffNote 是
	// 「只有明细/预览」时给查看器的可识别降级说明。
	DiffAvailable bool
	DiffNote      string
}

// ToolBlocks 返回当前所有完成工具行的快照(#43,#65):viewer 按 ID 找到
// 工具块,默认收起、Enter/Space 展开。历史明细与当前 cur 走同一份记录,
// 旧工具不会因为下一次调用开始就失去 diff/输出。
func (tv *toolView) ToolBlocks() []toolBlockInfo {
	if tv == nil {
		return nil
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	out := make([]toolBlockInfo, 0, len(tv.history)+8)
	seen := make(map[blockID]bool, len(tv.history)+1)
	for _, h := range tv.history {
		h.Details = append([]string(nil), h.Details...) // 不把内部切片交给调用方
		out = append(out, h)
		seen[h.ID] = true
	}
	// 布局在问询期间被摘掉时 Finish 不写屏,但状态仍记在 cur 上;布局回来后
	// 这行若仍在 transcript 里且没进历史,补一条给它(与 Ctrl-O 历史语义一致)。
	if tv.cur != nil && tv.cur.Duration != 0 && !seen[tv.cur.id] &&
		tv.trans != nil && tv.trans.has(tv.cur.id) {
		details := toolcard.Details(cardConfig(), tv.cur.State)
		if len(details) > 0 { // 空输出/拒绝没有可展开明细,不凭工具行本身造一条
			out = append(out, toolBlockInfo{
				ID: tv.cur.id, Name: tv.cur.Name, Details: details,
				OldText: tv.cur.Diff.Old, NewText: tv.cur.Diff.New,
			})
		}
	}
	if tv.tasks != nil { // #49:子代理进度块也能在 Ctrl+O 查看器里展开
		out = append(out, tv.tasks.blocksLocked()...)
	}
	return out
}

// ResetHistory 丢弃工具历史(/new 清屏、主题重印会整体重建 transcript):
// 旧块已经不在屏幕/账本里,留着只会占内存,也会让查看器指向不存在的块。
// 最近一次工具一并放掉:它的快照文本同样不再可展开;若它还在跑,收口时
// Finish 找不到运行行而返回 false,调用方补打历史行——账本里那行不会再丢。
func (tv *toolView) ResetHistory() {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	tv.history, tv.histBytes, tv.cur = nil, 0, nil
	tv.mu.Unlock()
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
		return false
	}
	tv.collapseLocked()
	// 渲染边界才做 OSC 8 链接化:存进 cur.Input 的必须是原始 map(snapshot 的
	// os.Stat、Finish 的 diff 复读都依赖它,转义序列进了数据链 diff 全错)。
	line := toolcard.Title(cardConfig(), toolcard.State{Name: name, Input: input})
	id := tv.trans.addLine(line, tv.termWidth())
	old := ""
	oldKnown := false
	if name == "write_file" || name == "edit_file" {
		old, oldKnown = tv.snapshot(input)
	}
	tv.cur = &liveTool{
		State: toolcard.State{Name: name, Input: input,
			Diff: toolcard.Diff{Old: old, OldKnown: oldKnown, Path: inputPath(input)}},
		id: id, trans: tv.trans,
	}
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
	return tv.cur != nil && tv.cur.id == id && tv.cur.Duration == 0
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
	tv.trans.updateBlock(id, toolcard.StreamingTitle(cardConfig(), name, input, chunk), tv.termWidth())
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
	tv.trans.updateBlock(id, toolcard.BackgroundTitle(cardConfig(), name, input, text, exitCode != 0, elapsed), tv.termWidth())
}

// Output 完整工具输出(agent 在 ToolCalled 前喂进来):展开时用全文,
// 不用 60 字预览。
func (tv *toolView) Output(name string, output string) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() {
		return
	}
	if tv.cur != nil && tv.cur.Name == name {
		tv.cur.Output = output
	}
}

// Finish 工具完成:原地改写运行行(成败字形 + 耗时 + 首行预览),并缓存
// write/edit 的 diff。返回 false = 没有对应运行行,调用方补打历史行。
func (tv *toolView) Finish(name string, input map[string]any, preview string, isErr bool, duration time.Duration) bool {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if tv.cur == nil || tv.cur.Name != name || tv.cur.Duration != 0 {
		return false
	}
	// #65:耗时只算真正执行的时间——等用户授权的那段不是工具在跑。
	if duration -= tv.cur.waited; duration < 0 {
		duration = 0
	}
	// 完成即终结任何挂起的问询状态:并发下 PermissionAsked 可能落在
	// PermissionResolved 之后、Finish 之前,不在这里清掉就会永远停在
	// 「等待确认」(#65 并发不变量)。
	tv.cur.Awaiting, tv.cur.waitStart = false, time.Time{}
	tv.cur.Preview, tv.cur.Duration = preview, duration
	denied := tv.cur.Denied || isDenial(preview) // 未执行:拒绝必须显示失败态,不能伪装成功
	failed := isErr || denied || commandFailed(name, preview)
	tv.cur.IsErr, tv.cur.Denied = failed, denied
	if failed {
		tv.cur.Diff.New = tv.cur.Diff.Old // 失败/拒绝:文件没变,别给出会误导的 diff
		if denied && strings.HasPrefix(preview, "用户拒绝") {
			tv.cur.Output = "" // 拒绝说明已在行内,展开没有更多信息
		}
	} else {
		tv.captureNewLocked(tv.cur)
	}
	// #65:明细在完成这一刻定稿(编辑的快照就是当时那份),历史与 Ctrl-O
	// 共用同一份;只有真的有明细才挂箭头/进历史。即使布局不在也要记账,
	// 之后回看才不会少一条。
	cfg := cardConfig()
	// diff 行由宿主在完成时预渲染一次(#88):渲染器属查看器面,本刀不碰;
	// 此后 Toggle / 折叠 / 重画 / ToolBlocks 都用这份结果,不再调 renderDiff。
	// 完成后两侧文本不再变(主题热切会整个清掉历史),与原先每次现算等价。
	if tv.cur.diffReady() && !tv.cur.IsErr {
		tv.cur.Diff.Lines = renderDiff(tv.cur.Diff.Old, tv.cur.Diff.New, false, false, tv.cur.Diff.Path)
	}
	details := toolcard.Details(cfg, tv.cur.State)
	base := toolcard.DoneLine(cfg, tv.cur.State)
	tv.rememberLocked(tv.cur, base, details)
	if !tv.enabledLocked() {
		// 固定布局不在(比如授权期间缩到 line-mode):完成态已记在 cur/history,
		// 由调用方打历史行。开跑时落下的块还在旧 transcript 里,布局回来会和
		// 历史行画成两行——只从账本撤掉(不在屏上,不写屏)。
		if c := tv.cur; c.trans != nil {
			c.trans.dropBlock(c.id)
		}
		return false
	}
	// 完成行统一走组件的 Title:生命周期态(等待/拒绝/未执行)由它选字形与
	// 配色,避免把「拒绝」按完成态画成带耗时的成功行(#65 状态支)。
	tv.trans.updateBlock(tv.cur.id, toolcard.Title(cfg, tv.cur.State), tv.termWidth())
	return true
}

// rememberLocked 把完成工具的明细快照进历史(#65)。details 为空 = 没有
// 可展开内容,不存也不挂箭头。快照按条数与字节双重封顶,淘汰最旧的块,
// 并把被淘汰块的行尾箭头收回,避免「有箭头却打不开」。
func (tv *toolView) rememberLocked(cur *liveTool, base string, details []string) {
	if len(details) == 0 {
		return
	}
	details = trimHistoryLines(details)
	// 只有两侧快照都可信才保存 diff 原文;超预算/未采样时如实降级,
	// 不能让查看器把「未取得旧内容」误读成空文件(#65 复核)。
	ready := cur.diffReady() && !cur.IsErr
	oldText, newText := "", ""
	if ready {
		oldText, newText = cur.Diff.Old, cur.Diff.New
	}
	diffAvailable := ready && len(oldText)+len(newText) <= toolHistorySnapshot
	diffNote := ""
	if (cur.Name == "write_file" || cur.Name == "edit_file") && !cur.IsErr && !diffAvailable {
		if !ready {
			diffNote = "仅预览,无完整 diff(编辑前快照不可用)"
		} else {
			diffNote = "仅明细,无全屏 diff(快照超出回看预算)"
		}
	}
	if !diffAvailable {
		oldText, newText = "", ""
	}
	info := toolBlockInfo{
		ID: cur.id, Name: cur.Name, Details: details,
		OldText: oldText, NewText: newText, Path: inputPath(cur.Input), base: base,
		DiffAvailable: diffAvailable, DiffNote: diffNote,
	}
	info.size = len(base) + len(info.Path) + len(oldText) + len(newText) + len(diffNote)
	for _, l := range details {
		info.size += len(l)
	}
	tv.history = append(tv.history, info)
	tv.histBytes += info.size
	tv.evictLocked()
}

// trimHistoryLines 单条明细行封顶:diff/输出里的一行也可能极长,查看器
// 本来就会按宽度截断显示,历史里没必要常驻全文。
func trimHistoryLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		if len(l) > toolHistoryLineMax {
			l = textcut.Cut(l, toolHistoryLineMax) + "…"
		}
		out[i] = l
	}
	return out
}

func (tv *toolView) evictLocked() {
	for len(tv.history) > toolHistoryMax {
		tv.dropOldestLocked()
	}
	for tv.histBytes > toolHistoryBytes && len(tv.history) > 1 {
		tv.dropOldestLocked()
	}
}

func (tv *toolView) dropOldestLocked() {
	old := tv.history[0]
	tv.history = tv.history[1:]
	tv.histBytes -= old.size
	if old.base != "" && tv.trans != nil {
		// 明细已不在,行尾箭头也必须消失;否则查看器里又是一条「有箭头
		// 打不开」的假提示。updateBlock 在回看中只改账本,不抢屏。
		tv.trans.updateBlock(old.ID, old.base, tv.termWidth())
	}
}

// Toggle 展开/收起最近一次工具的输出(Ctrl-O)。
func (tv *toolView) Toggle() {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() {
		return
	}
	cur := tv.cur
	if cur == nil || cur.Duration == 0 || !tv.trans.has(cur.id) { // 运行中/不存在:没东西可展开
		return
	}
	width := tv.termWidth()
	cfg := cardConfig()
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
	tv.trans.removeBlocks(cur.detailIDs)
	cur.Expanded, cur.detailIDs = false, nil
	tv.trans.updateBlock(cur.id, toolcard.Title(cardConfig(), cur.State), tv.termWidth())
	tv.trans.repaint(tv.termWidth())
}

// snapshot 执行前读旧文件(write/edit)。ok 表示内容可信:
// 文件不存在按空文件处理(新建),空文件读回 "" 也可信;超过上限或
// 读失败则 ok=false——调用方不得把 "" 当成空文件做 diff。
func (tv *toolView) snapshot(input map[string]any) (string, bool) {
	path := inputPath(input)
	if path == "" {
		return "", false
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(tv.base, path)
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", true // 新建文件:旧内容确为空
		}
		return "", false
	}
	if info.Size() > toolSnapshotMax {
		return "", false // 大文件不采样:没有可信旧内容,也就没有 diff
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", false
	}
	return string(data), true
}

// captureNewLocked 取执行后的内容:write 用入参,edit 读回文件(读不到
// 就在旧内容上按 old/new 推演,保证模态/展开仍有预览)。
// 旧快照不可信时直接放弃:不读回可能很大的整文件,也不伪造 diff。
func (tv *toolView) captureNewLocked(cur *liveTool) {
	if !cur.Diff.OldKnown {
		cur.Diff.New, cur.Diff.NewKnown = "", false
		return
	}
	switch cur.Name {
	case "write_file":
		cur.Diff.New, _ = cur.Input["content"].(string)
		cur.Diff.NewKnown = true
	case "edit_file":
		path := inputPath(cur.Input)
		if path != "" {
			abs := path
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(tv.base, path)
			}
			if data, err := os.ReadFile(abs); err == nil {
				cur.Diff.New = string(data)
				cur.Diff.NewKnown = true
				return
			}
		}
		old, _ := cur.Input["old_string"].(string)
		newText, _ := cur.Input["new_string"].(string)
		replaceAll, _ := cur.Input["replace_all"].(bool)
		count := 1
		if replaceAll {
			count = -1
		}
		if old != "" {
			cur.Diff.New = strings.Replace(cur.Diff.Old, old, newText, count)
			cur.Diff.NewKnown = true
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

// inputPath 取 write/edit 入参里的文件路径:宿主的文件快照(snapshot /
// captureNewLocked)与历史记录按它读盘,组件不碰。
func inputPath(input map[string]any) string {
	p, _ := input["path"].(string)
	return p
}
