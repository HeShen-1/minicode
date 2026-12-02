package main

// widthToolBody 在 transcript 锁内按宽排版并管理自己的缓存(#102)。
// 同一快照在所有宽度返回固定行数,让子块索引和回看锚点保持有效。
type widthToolBody interface {
	rows(width int) []string
}

// toolBodyRow 记录子块属主(#98)。按宽排版的子块各占一行,手动明细照旧折行。
type toolBodyRow struct {
	owner blockID
	body  widthToolBody
	index int
}

// replaceToolBody 一次提交标题、子块和兼容镜像(#98),避免重画看到混合状态。
func (t *transcript) replaceToolBody(owner blockID, title string, details []string, body widthToolBody, width int, paint bool) {
	t.replaceBody(owner, title, details, body, width, paint, false)
}

func (t *transcript) replaceBody(owner blockID, title string, details []string, body widthToolBody, width int, paint, singleLine bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.blockByID(owner) == nil {
		return
	}
	anchor, anchored := t.viewportAnchorLocked()
	anchorIndex := -1
	if anchored && singleLine {
		if block := t.blockByID(anchor.id); block != nil && block.toolBody != nil && block.toolBody.owner == owner {
			anchorIndex = block.toolBody.index
		}
	}
	n := 0
	for _, block := range t.blocks {
		if block.toolBody != nil && block.toolBody.owner == owner {
			continue
		}
		if block.id == owner {
			block.setRaw(title)
			if singleLine && !block.singleLine {
				block.singleLine = true
				block.cachedW = 0
			}
		}
		t.blocks[n], t.lines[n] = block, block.raw
		n++
	}
	clear(t.blocks[n:])
	clear(t.lines[n:])
	t.blocks, t.lines = t.blocks[:n], t.lines[:n]
	if width > 0 {
		t.width = width
	}
	if body != nil {
		details = body.rows(t.width)
	}
	start := t.blockIndex(owner)
	for i, line := range details {
		idx := start + 1 + i
		t.insertBlockAtLocked(idx, line)
		t.blocks[idx].toolBody = &toolBodyRow{owner: owner, body: body, index: i}
	}
	t.moveRowLocked()
	if anchored {
		if t.blockByID(anchor.id) == nil {
			// #98:顶行所在的子块被替换时,回到同一工具的标题。
			anchor = viewportAnchor{id: owner}
			if anchorIndex >= 0 && len(details) > 0 {
				anchor.id = t.blocks[start+1+min(anchorIndex, len(details)-1)].id
			}
		}
		t.restoreViewportLocked(anchor)
	}
	// #98:锚点恢复后若正文缩短使 offset 归零,重画以清除旧视口行。
	// #103:钳位归零时仅重画一次;仍在回看就只更新账本。
	if paint && t.offset == 0 {
		t.repaintLocked(t.width)
	}
}
