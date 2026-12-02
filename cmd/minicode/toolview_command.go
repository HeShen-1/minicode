// toolview_command.go — 命令流刷新和后台收口独立于工具卡的通用生命周期(#102)。
package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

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

// commandFailed #65:run_command 的非零退出码在工具层不是错误(结果照常回传
// 模型),但工具行必须显示失败态——「✔ … → exit 3」读起来像成功。
// preview 是工具输出(截到 60 字),形如 "[exit 3]\n…"。
func commandFailed(name, preview string) bool {
	if name != "run_command" {
		return false
	}
	code, ok := strings.CutPrefix(preview, "[exit ")
	if !ok {
		return false
	}
	code, _, _ = strings.Cut(code, "]")
	n, err := strconv.Atoi(strings.TrimSpace(code))
	return err == nil && n != 0
}
