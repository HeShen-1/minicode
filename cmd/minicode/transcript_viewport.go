package main

// viewportAnchor 用稳定的块 ID 与块内行保存阅读位置(#35/#98)。
type viewportAnchor struct {
	id  blockID
	row int
}

func (t *transcript) viewportAnchorLocked() (viewportAnchor, bool) {
	if t.offset == 0 {
		return viewportAnchor{}, false
	}
	top := max(0, t.totalRowsLocked()-t.offset-t.visible())
	for _, b := range t.blocks {
		rows := len(b.rows(t.width))
		if top < rows {
			return viewportAnchor{id: b.id, row: top}, true
		}
		top -= rows
	}
	return viewportAnchor{}, false
}

func (t *transcript) restoreViewportLocked(anchor viewportAnchor) {
	if block := t.blockByID(anchor.id); block != nil {
		row := t.blockStartRow(anchor.id) + min(anchor.row, max(0, len(block.rows(t.width))-1))
		t.offset = max(0, t.totalRowsLocked()-row-t.visible())
		return
	}
	t.offset = 0
}

// reflow 一步换宽重折与换区;回看时保持顶部阅读位置(#35)。
func (t *transcript) reflow(width, top, bottom int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if top <= 0 || bottom < top {
		return
	}
	anchor, anchored := t.viewportAnchorLocked()
	if width > 0 {
		t.width = width
	}
	t.top, t.bottom = top, bottom
	if anchored {
		t.restoreViewportLocked(anchor)
	} else {
		t.offset = 0
	}
	t.moveRowLocked()
}
