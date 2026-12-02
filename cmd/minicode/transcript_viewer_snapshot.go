package main

import "io"

// 查看器独占终端。异步后台完成仍按正常顺序记账,退出后由宿主重画。
func (t *transcript) suspendPainting() func() {
	t.mu.Lock()
	out, frame := t.out, t.frame
	t.out, t.frame = io.Discard, nil
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		t.out, t.frame = out, frame
		t.mu.Unlock()
	}
}

// 工具明细和标题取自同一时刻。冻结原文即可支持查看器改窗、展开和导出。
func (tv *toolView) viewerSnapshot(t *transcript) (*transcript, []toolBlockInfo) {
	var tools []toolBlockInfo
	if tv != nil {
		tv.mu.Lock()
		defer tv.mu.Unlock()
		tools = tv.toolBlocksLocked()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	copy := &transcript{}
	for _, block := range t.blocks {
		if block.toolBody == nil {
			cloned := newBlock(block.id, block.raw)
			cloned.explorationTitle = block.explorationTitle
			copy.blocks = append(copy.blocks, cloned)
		}
	}
	return copy, tools
}
