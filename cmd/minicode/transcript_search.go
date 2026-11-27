// transcript_search.go — 全场查看器的搜索与命中导航(#43;#65 复核)。
//
// 展开或收起一个工具块会整体替换查看器的行表,行号随即作废。命中因此
// 不能拿行号当身份:这里用「块 ID + 块内第几条命中」做锚点,行表每次
// 重建都按它把当前命中找回来。搜索、n/N、重建后的同步只走这一处,
// 搜索结果始终与可见行一致。
package main

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/theme"
)

// hitAnchor 是一条命中的稳定身份:所在块 + 它是该块里第几条命中(从 0 数)。
// 块 ID 不随展开漂移;块内序号在同一块的明细重新出现后恢复原值。
type hitAnchor struct {
	block blockID
	rank  int
	ok    bool
}

// searchTranscriptRows 大小写不敏感子串匹配(中文可用):返回命中行下标。
func searchTranscriptRows(rows []transcriptRow, q string) []int {
	if q == "" {
		return nil
	}
	needle := strings.ToLower(q)
	var hits []int
	for i, r := range rows {
		if strings.Contains(strings.ToLower(r.text), needle) {
			hits = append(hits, i)
		}
	}
	return hits
}

// highlightMatch 把行内命中子串用 Accent 高亮(纯函数,rune 安全)。
func highlightMatch(text, q string, th theme.Theme) string {
	if q == "" {
		return text
	}
	lower := []rune(strings.ToLower(text))
	needle := []rune(strings.ToLower(q))
	if len(needle) == 0 {
		return text
	}
	st := lipgloss.NewStyle()
	if th.Colors.Accent != "" {
		st = st.Foreground(lipgloss.Color(th.Colors.Accent))
	} else {
		st = st.Reverse(true) // plain 无色:反色高亮
	}
	runes := []rune(text)
	var b strings.Builder
	i := 0
	for i+len(needle) <= len(lower) {
		j := 0
		for j < len(needle) && lower[i+j] == needle[j] {
			j++
		}
		if j == len(needle) {
			b.WriteString(st.Render(string(runes[i : i+len(needle)])))
			i += len(needle)
			continue
		}
		b.WriteRune(runes[i])
		i++
	}
	b.WriteString(string(runes[i:]))
	return b.String()
}

// search 设置查询词并跳到第一条命中:搜到即可直接 Enter 展开所在块。
// 查询词一换,旧锚点作废。
func (st *transcriptViewState) search(q string) {
	st.query = q
	st.syncHits(hitAnchor{})
	if len(st.hits) > 0 {
		st.focusHit()
	}
}

// syncHits 用当前可见行重算命中(#65 复核):展开/收起会整体替换 st.rows,
// 旧行号必须立即作废,否则 n/N 会越界或把焦点放到错误的块。
// anchor 是重建前的命中锚点,同一条命中还在就回到它;它所在的块暂时没有
// 这条命中(明细被收起)时,当前命中只是替身——锚点原样保留,命中全部
// 消失也一样——重新展开后还能回到原来那一条,而不是块里的第一条。查询词
// 一清,锚点作废。
func (st *transcriptViewState) syncHits(anchor hitAnchor) {
	st.hits, st.hitIdx = nil, 0
	if st.query == "" {
		st.anchor = hitAnchor{}
		return
	}
	st.hits = searchTranscriptRows(st.rows, st.query)
	if len(st.hits) == 0 {
		return
	}
	st.hitIdx = st.hitIndexFor(anchor)
	if cur := st.hitAnchorOf(st.hitIdx); !anchor.ok || cur == anchor || !hasBlock(st.rows, anchor.block) {
		st.anchor = cur // 块已不在行表里(理论上不会发生)才算锚点失效
	}
}

// hitIndexFor 按锚点在重算后的命中里找下标:同块同序号优先;块内命中
// 变少(收起后只剩标题行命中)取该块最后一条;块里已无命中退回第一条。
func (st *transcriptViewState) hitIndexFor(anchor hitAnchor) int {
	if !anchor.ok {
		return 0
	}
	last, seen := -1, 0
	for j, r := range st.hits {
		if st.rows[r].block != anchor.block {
			continue
		}
		if seen == anchor.rank {
			return j
		}
		seen++
		last = j
	}
	if last >= 0 {
		return last
	}
	return 0
}

// hitAnchorOf 取第 idx 条命中的锚点;下标失效返回 ok=false。
func (st *transcriptViewState) hitAnchorOf(idx int) hitAnchor {
	if idx < 0 || idx >= len(st.hits) {
		return hitAnchor{}
	}
	r := st.hits[idx]
	if r < 0 || r >= len(st.rows) {
		return hitAnchor{}
	}
	anchor := hitAnchor{block: st.rows[r].block, ok: true}
	for j := 0; j < idx; j++ {
		if p := st.hits[j]; p >= 0 && p < len(st.rows) && st.rows[p].block == anchor.block {
			anchor.rank++
		}
	}
	return anchor
}

// focusHit 把视口和选中块移到当前命中,并记下它的锚点。
func (st *transcriptViewState) focusHit() {
	st.anchor = st.hitAnchorOf(st.hitIdx)
	st.offset = st.hits[st.hitIdx]
	st.cursor = st.rows[st.hits[st.hitIdx]].block
}

// jumpHit 在 n/N 间移动;陈旧下标先按锚点重算,绝不直接索引 st.rows。
func (st *transcriptViewState) jumpHit(d int) bool {
	if len(st.hits) == 0 {
		return false // 命中已随折叠清空:行表没再变,仍是无操作
	}
	if st.hitIdx < 0 || st.hitIdx >= len(st.hits) || st.hits[st.hitIdx] >= len(st.rows) {
		st.syncHits(st.anchor)
		if len(st.hits) == 0 {
			return false
		}
	}
	st.hitIdx = (st.hitIdx + d + len(st.hits)) % len(st.hits)
	st.focusHit()
	return true
}

// rebuildTranscriptView 按展开态重铺行,并把搜索命中、当前焦点和视口同步到
// 新行表;展开/收起、初始铺行都走这一条路径。
func rebuildTranscriptView(st *transcriptViewState, trans *transcript, tools []toolBlockInfo, width int) {
	toggled := st.cursor // 展开态只经 toggle 改变,动的就是选中块
	st.tools = tools
	st.rows = buildTranscriptRows(trans, tools, st.expanded, width)
	if len(st.rows) > 0 && !hasBlock(st.rows, st.cursor) {
		st.cursor = st.rows[0].block
		toggled = st.cursor
	}
	st.syncHits(st.anchor)
	st.settleViewport(toggled)
}

// settleViewport 展开态变化后校正视口:
//   - 被操作的块仍持有当前命中(重新展开命中所在的块):视口回到命中行,
//     等于还原收起前的画面;
//   - 否则留在用户刚才看的位置,只保证选中块没有滑出屏幕上方——收起一个
//     命中所在的块之后,刚操作的行不能消失,视口也不能被拽去别处的命中。
func (st *transcriptViewState) settleViewport(toggled blockID) {
	if len(st.hits) > 0 {
		r := st.hits[st.hitIdx]
		if r >= 0 && r < len(st.rows) && st.rows[r].block == toggled {
			st.offset = r
			return
		}
	}
	if h := rowOfBlock(st.rows, st.cursor); h < st.offset {
		st.offset = h
	}
}

// reflowTranscriptView 终端改窗后按新宽度重铺行(#65)。选中的块、查询词、
// 展开态和当前命中都按块 ID 记,重铺后原样保留;视口锚在重铺前顶部那一行
// 所在的块及其块内行序——宽度一变折行数就变,沿用旧 offset 会指到别处。
func reflowTranscriptView(st *transcriptViewState, trans *transcript, tools []toolBlockInfo, width int) {
	top, nth := st.topAnchor()
	rebuildTranscriptView(st, trans, tools, width)
	if !hasBlock(st.rows, top) {
		return
	}
	start, rows := rowOfBlock(st.rows, top), 0
	for _, r := range st.rows[start:] {
		if r.block != top {
			break
		}
		rows++
	}
	if nth >= rows {
		nth = rows - 1
	}
	st.offset = start + nth
}

// topAnchor 视口顶部那一行所在的块,以及它是该块的第几行(从 0 数)。
func (st *transcriptViewState) topAnchor() (blockID, int) {
	if len(st.rows) == 0 {
		return -1, 0
	}
	i := st.offset
	if i < 0 {
		i = 0
	}
	if i >= len(st.rows) {
		i = len(st.rows) - 1
	}
	top := st.rows[i].block
	nth := 0
	for j := i - 1; j >= 0 && st.rows[j].block == top; j-- {
		nth++
	}
	return top, nth
}
