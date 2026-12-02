// toolview_history.go — 工具视图的历史记录:完成工具的明细快照(#43 / #65),
// 供 Ctrl-O 全场查看器回看本轮所有工具,而不只认最近一次。记什么、怎么读
// (ToolBlocks)、改写记录的完成行(settleHistoryLocked,#86)、淘汰最旧的记录并
// 收回它行尾的箭头,都在这里。从 toolview.go 纯搬而来(#88),一行未改;读写都
// 在 tv.mu 内,调用方持锁。
package main

import (
	"io"
	"slices"

	"github.com/HeShen-1/minicode/internal/textcut"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

// toolBlockInfo 给全场查看器用的工具块快照(#43):行号会漂,块 ID 不会。
type toolBlockInfo struct {
	ID               blockID
	Name             string
	Details          []string // 展开明细(已截断);空 = 无明细
	OldText          string   // #50:write/edit 的 diff 两侧,供查看器 d 打开全屏
	NewText          string
	Path             string       // #65:diff 查看器按扩展名着色
	viewerTitle      string       // #103:成功摘要沿用查看器的历史格式。
	base             string       // 不加展开箭头的完成行;淘汰时用它收回行尾箭头
	size             int          // 本条在历史预算里的近似字节数
	pendingTail      *commandTail // #103:历史淘汰时停止为仍在后台的进程保留显示缓存。
	inlineTranscript *transcript  // #98:预览子块随历史淘汰,缩到行模式时也能清掉。

	// #65 复核:DiffAvailable 才允许 d 打开全屏 diff;DiffNote 是
	// 「只有明细/预览」时给查看器的可识别降级说明。
	DiffAvailable bool
	DiffNote      string
}

// bindLineModeCompletion 将可信历史绑定到矮屏实际写入的标题块(#98)。
func (tv *toolView) bindLineModeCompletion(out io.Writer, name, line string) bool {
	if tv == nil {
		return false
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	cur := tv.cur
	if cur == nil || cur.Name != name || !cur.lineModeCompletion {
		return false
	}
	cur.lineModeCompletion = false
	if dynamic, ok := out.(dynamicWriter); ok {
		out = dynamic.get()
	}
	writer, ok := out.(transWriter)
	if !ok || writer.t != cur.trans {
		return false
	}
	if cur.tail != nil && cur.tail.settled {
		line = toolcard.Title(cardConfig(), cur.State)
	}
	id, written := writer.completionLine(line)
	if written {
		for i := range tv.history {
			if tv.history[i].ID == cur.id {
				tv.history[i].ID = id
				break
			}
		}
		cur.id = id
		if cur.explorationTitle != "" {
			writer.t.setExplorationTitle(id, cur.explorationTitle)
		}
		if cur.tail != nil {
			tv.paintTailLocked(cur) // #103:移交和退出可能均先于块号迁移;账本始终记录最新终态。
		} else {
			tv.redrawLocked(cur) // #98:补上 Finish 到实际写入之间恰好增高的情况。
		}
	}
	return true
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
	return tv.toolBlocksLocked()
}

func (tv *toolView) toolBlocksLocked() []toolBlockInfo {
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
	tv.generation++
	if tv.cur != nil {
		tv.cur.tail.discardBuffer()
	}
	for b := range tv.backgroundBinds {
		b.card = nil
		b.tail.discardBuffer()
	}
	clear(tv.backgroundBinds)
	tv.active = nil
	tv.exploration = nil
	tv.history, tv.histBytes, tv.cur = nil, 0, nil
	tv.mu.Unlock()
}

// rememberLocked 把完成工具的明细快照进历史(#65)。details 为空 = 没有
// 可展开内容,不存也不挂箭头。快照按条数与字节双重封顶,淘汰最旧的块,
// 并把被淘汰块的行尾箭头收回,避免「有箭头却打不开」。
func (tv *toolView) rememberLocked(cur *liveTool, base string, details []string) {
	if len(details) == 0 {
		if cur.tail != nil && cur.tail.settled {
			for i, h := range tv.history {
				if h.ID == cur.id && h.inlineTranscript == cur.trans {
					tv.histBytes -= h.size
					tv.history = slices.Delete(tv.history, i, i+1)
					break
				}
			}
		}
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
	// #98:信任快照与比较时开放全屏,会话总字节预算仍由 evictLocked 执行。
	diffAvailable := ready && cur.DiffStats.CountsKnown
	diffNote := ""
	if (cur.Name == "write_file" || cur.Name == "edit_file") && !cur.IsErr && !diffAvailable {
		if !ready {
			diffNote = "仅预览,无完整 diff(编辑前快照不可用)"
		} else {
			diffNote = "仅明细,无全屏 diff(差异超出比较预算)"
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
	if cur.inline != nil || cur.tail != nil {
		info.inlineTranscript = cur.trans
	}
	info.size = len(base) + len(info.Path) + len(oldText) + len(newText) + len(diffNote)
	if cur.tail != nil {
		if cur.tail.background != 0 && !cur.tail.settled {
			info.pendingTail = cur.tail
		}
		info.viewerTitle = cur.tail.viewerTitle
		info.size += len(info.viewerTitle)
		for _, line := range cur.tail.final {
			info.size += len(line.Text)
		}
	}
	for _, l := range details {
		info.size += len(l)
	}
	if cur.tail != nil && cur.tail.settled {
		for i, old := range tv.history {
			if old.ID == cur.id && old.inlineTranscript == cur.trans {
				tv.history[i] = info
				tv.histBytes += info.size - old.size
				tv.evictLocked()
				return
			}
		}
	}
	tv.history = append(tv.history, info)
	tv.histBytes += info.size
	tv.evictLocked()
}

// settleHistoryLocked 把 ID 对应的历史记录的完成行换成 base(#86):后台结束
// 是同一张卡的终态,记录里的旧行不换掉,淘汰时 dropOldestLocked 就会把
// 「已转后台」那一行写回屏。原地改而不删了重追加,是为了保住它在淘汰
// 顺序里的位置;size 与 histBytes 按行长差同步。返回是否找到了记录。
func (tv *toolView) settleHistoryLocked(id blockID, base string) bool {
	for i := range tv.history {
		h := &tv.history[i]
		if h.ID != id {
			continue
		}
		delta := len(base) - len(h.base)
		h.base, h.size = base, h.size+delta
		tv.histBytes += delta
		tv.evictLocked()
		return true
	}
	return false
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
	tv.history[0] = toolBlockInfo{} // #98:淘汰后也从底层数组释放快照引用。
	tv.history = tv.history[1:]
	tv.histBytes -= old.size
	old.pendingTail.discardBuffer()
	if old.inlineTranscript != nil {
		old.inlineTranscript.replaceToolBody(old.ID, old.base, nil, nil, 0, old.inlineTranscript == tv.trans)
	} else if old.base != "" && tv.trans != nil {
		// 明细已不在,行尾箭头也必须消失;否则查看器里又是一条「有箭头
		// 打不开」的假提示。updateBlock 在回看中只改账本,不抢屏。
		tv.trans.updateBlock(old.ID, old.base, tv.termWidth())
	}
}
