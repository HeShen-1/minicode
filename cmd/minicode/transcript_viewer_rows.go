package main

// buildTranscriptRows 把 transcript 的逻辑块铺成查看器行(#43):工具块默认
// 收起成一行(▸),展开后插入明细;每一行都折到查看器宽度以内(#69:折行
// SGR 感知,见 transcript_viewer_color.go)。SGR 原样保留。
func buildTranscriptRows(trans *transcript, tools []toolBlockInfo, expanded map[blockID]bool, width int) []transcriptRow {
	if width < 20 {
		width = 20
	}
	details := make(map[blockID]toolBlockInfo, len(tools))
	for _, t := range tools {
		details[t.ID] = t
	}
	type viewerBlock struct {
		id          blockID
		raw         string
		exploration bool
	}
	trans.mu.Lock()
	blocks := make([]viewerBlock, 0, len(trans.blocks))
	for _, b := range trans.blocks {
		if b.toolBody != nil {
			continue // #98:查看器只从标题展开,避免预览进入搜索、导出和灌回。
		}
		blocks = append(blocks, viewerBlock{id: b.id, raw: b.viewerRaw(), exploration: b.explorationTitle != ""})
	}
	trans.mu.Unlock()

	var rows []transcriptRow
	for _, b := range blocks {
		if info, ok := details[b.id]; ok {
			d := info.Details
			if info.viewerTitle != "" {
				b.raw = info.viewerTitle
			}
			// 行内已经带着主题的展开箭头(task 标题还有前导 ▸);查看器自己
			// 用左侧标记表达同一件事,先剥掉旧标记,避免「▸ … ▸」双箭头。
			text := stripToolMark(b.raw)
			if len(d) == 0 {
				// 没有明细的工具块按普通行显示,不能留着旧箭头假装可展开。
				rows = append(rows, wrapViewerRows(text, "", b.id, width)...)
				continue
			}
			mark := "▸"
			if expanded[b.id] {
				mark = "▾"
			}
			rows = append(rows, wrapViewerRows(mark+" "+text, "", b.id, width)...)
			if expanded[b.id] {
				// 明细沿用 live 画面的四格缩进;缩进放在 SGR 之前,不占行色。
				for _, line := range d {
					rows = append(rows, wrapViewerRows(line, "    ", b.id, width-4)...)
				}
			}
			continue
		}
		if b.exploration {
			rows = append(rows, wrapViewerRows(b.raw, "", b.id, width)...)
			continue
		}
		for _, ln := range wrapDisplay(b.raw, width) {
			rows = append(rows, transcriptRow{ln, b.id})
		}
	}
	return rows
}
