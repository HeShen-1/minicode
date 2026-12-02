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
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.blockByID(owner) == nil {
		return
	}
	anchor, anchored := t.viewportAnchorLocked()
	n := 0
	for _, block := range t.blocks {
		if block.toolBody != nil && block.toolBody.owner == owner {
			continue
		}
		if block.id == owner {
			block.setRaw(title)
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
		}
		t.restoreViewportLocked(anchor)
	}
	// #98:锚点恢复后若正文缩短使 offset 归零,重画以清除旧视口行。
	// #103:调用方若要求回看期间严格零写屏,须在进入此处前限制 paint。
	if paint && t.offset == 0 {
		t.repaintLocked(t.width)
	}
}
