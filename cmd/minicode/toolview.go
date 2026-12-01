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

	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

const (
	// toolDetailMaxLines 是 shell 输出的截断上限:shell.go 的 truncateShellOutput
	// 用它封顶命令输出。工具卡明细的上限随实现迁进了组件(#88,toolcard 的
	// detailMaxLines),两处同值只是沿革,互不引用。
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
//
// #86:命令超时转后台只是同一张卡的延续,后台结束才是它的终态。原先这里只
// 改屏上那一行,tv.cur 与历史记录仍停在转后台那一行——之后 Ctrl-O 会把
// 旧行盖回来,记录被淘汰时也把旧行写回屏。所以终态要同时写回 cur(还是
// 当前卡时)和历史记录(两路都可能有),不只写块。
func (tv *toolView) FinishBackground(id blockID, name string, input map[string]any, text string, exitCode int, elapsed time.Duration) {
	if tv == nil {
		return
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.enabledLocked() {
		return
	}
	cfg := cardConfig()
	failed := exitCode != 0
	// 耗时为 0 时给 1ns:formatDuration(0) 为空,且 Duration == 0 是「运行中」
	// 的哨兵——不给正值,完成字形出不来,这张卡还会被当成在跑(#86)。
	if elapsed <= 0 {
		elapsed = time.Nanosecond
	}
	if cur := tv.cur; cur != nil && cur.id == id {
		finished := cur.Duration != 0 // Finish 是否已经跑过
		cur.Preview, cur.IsErr, cur.Duration = text, failed, elapsed
		base := toolcard.DoneLine(cfg, cur.State)
		if finished {
			tv.settleHistoryLocked(id, base)
		} else {
			// Finish 没来得及跑的边角:还没有记录,按完成的规矩补一条(有明细才存)。
			tv.rememberLocked(cur, base, toolcard.Details(cfg, cur.State))
		}
		// 箭头跟着 Expanded / HasDetails 走,由 Title 决定。
		tv.trans.updateBlock(id, toolcard.Title(cfg, cur.State), tv.termWidth())
		return
	}
	// cur 已换人:只认块 ID。有历史记录 = 有明细 = 行尾有箭头,补上新 base 后
	// 由宿主加回箭头(记录只有 cur 能展开,一律是 ▸);没有记录就没有箭头,
	// 与收口前的字节完全一致。
	base := toolcard.DoneLine(cfg, toolcard.State{Name: name, Input: input, Preview: text, IsErr: failed, Duration: elapsed})
	line := base
	if tv.settleHistoryLocked(id, base) {
		line = cfg.Theme.DecorateToolRow(base, false)
	}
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
