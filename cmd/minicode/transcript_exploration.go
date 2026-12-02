package main

import (
	"github.com/HeShen-1/minicode/internal/tui"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

// appendExplorationCall 追加查看器标题的账本位置，与原位替换组头同锁。
// 其他异步输出保持自己的块顺序，不会夹到组的主界面树轨中间。
func (t *transcript) appendExplorationCall(owner blockID, raw, firstTitle string, rows []toolcard.ExplorationRow, width int) blockID {
	t.mu.Lock()
	defer t.mu.Unlock()
	anchor, anchored := t.viewportAnchorLocked()
	head := t.blockByID(owner)
	if firstTitle != "" {
		head.explorationTitle = firstTitle
	}
	id := t.newBlockLocked(raw)
	t.blocks[len(t.blocks)-1].explorationHidden = true
	t.open = false
	t.updateExplorationLocked(head, rows, width, anchor, anchored, true)
	return id
}

func (t *transcript) finishExplorationCall(owner, id blockID, raw, title string, rows []toolcard.ExplorationRow, width int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	anchor, anchored := t.viewportAnchorLocked()
	i := t.blockIndex(id)
	t.blocks[i].setRaw(raw)
	t.blocks[i].explorationTitle = title
	t.lines[i] = raw
	t.updateExplorationLocked(t.blockByID(owner), rows, width, anchor, anchored, true)
}

func (t *transcript) setExplorationTitle(id blockID, title string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if block := t.blockByID(id); block != nil {
		block.explorationTitle = title
	}
}

func (t *transcript) detachExplorationCall(owner, id blockID, firstTitle string, rows []toolcard.ExplorationRow) {
	t.mu.Lock()
	defer t.mu.Unlock()
	anchor, anchored := t.viewportAnchorLocked()
	t.blockByID(id).explorationHidden = false
	head := t.blockByID(owner)
	if rows == nil {
		head.explorationTitle = firstTitle
	}
	t.updateExplorationLocked(head, rows, t.width, anchor, anchored, false)
}

func (t *transcript) updateExplorationLocked(head *tblock, rows []toolcard.ExplorationRow, width int, anchor viewportAnchor, anchored, paint bool) {
	head.explorationRows = rows
	head.cachedW, head.cacheRows = 0, nil
	t.width = width
	t.moveRowLocked()
	if anchored {
		t.restoreViewportLocked(anchor)
	}
	if paint && t.offset == 0 {
		t.repaintLocked(width)
	}
}

func wrapExplorationRows(rows []toolcard.ExplorationRow, width int) []string {
	var result []string
	for _, row := range rows {
		lead, follow := row.Lead, row.Follow
		indent := tui.TerminalWidth(lead)
		if width-indent < 2 {
			lead, follow, indent = "", "", 0
		}
		lines := wrapDisplay(row.Text, width-indent)
		pairViewerLinks(lines)
		for i, line := range lines {
			if i == 0 {
				result = append(result, lead+line)
			} else {
				result = append(result, follow+line)
			}
		}
	}
	return result
}
