package main

// toolBodyRow 记录子块属主(#98)。紧凑预览在 resize 后仍是一行,手动明细照旧折行。
type toolBodyRow struct {
	owner   blockID
	preview *inlineDiffPreview
	index   int
}

// replaceToolBody 一次提交标题、子块和兼容镜像(#98),避免重画看到混合状态。
func (t *transcript) replaceToolBody(owner blockID, title string, details []string, preview *inlineDiffPreview, width int, paint bool) {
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
	if preview != nil {
		details = preview.rows(t.width)
	}
	start := t.blockIndex(owner)
	for i, line := range details {
		idx := start + 1 + i
		t.insertBlockAtLocked(idx, line)
		t.blocks[idx].toolBody = &toolBodyRow{owner: owner, preview: preview, index: i}
	}
	t.moveRowLocked()
	if anchored {
		if t.blockByID(anchor.id) == nil {
			// #98:顶行所在的子块被替换时,回到同一工具的标题。
			anchor = viewportAnchor{id: owner}
		}
		t.restoreViewportLocked(anchor)
	}
	if paint && t.offset == 0 {
		t.repaintLocked(t.width)
	}
}
