package ui

// wrapIndex 在 [0, total) 范围内按步长循环移动索引；total <= 0 时返回 0。
func wrapIndex(cur, delta, total int) int {
	if total <= 0 {
		return 0
	}
	return ((cur+delta)%total + total) % total
}

// clampScrollWindow 将游标与视口偏移收敛到 [0, total) 与可见窗口 windowSize 内，
// 供 @file、/slash、行内选项选择器与 setup 供应商列表共用。
func clampScrollWindow(selected, offset, total, windowSize int) (int, int) {
	if total <= 0 {
		return 0, 0
	}
	selected = min(max(0, selected), total-1)
	if windowSize <= 0 {
		return selected, 0
	}
	if selected < offset {
		offset = selected
	} else if selected >= offset+windowSize {
		offset = selected - windowSize + 1
	}
	maxOff := max(0, total-windowSize)
	offset = min(max(0, offset), maxOff)
	return selected, offset
}
