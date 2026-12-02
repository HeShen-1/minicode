// Package tailbox 为命令工具卡提供有界输出快照和纯行渲染(#101, ADR-0001)。
package tailbox

import (
	"bytes"
	"cmp"
	"slices"
	"unicode"

	"github.com/rivo/uniseg"
)

const (
	MaxLineBytes = 4096
	// #101:运行至多 5 行,失败保留 6 行,两种状态共用这一份环。
	completedLines = 6
	detailLines    = 30
)

type Stream uint8

const (
	Stdout Stream = iota
	Stderr
)

// Line 是一行已净化的快照。Truncated 标记达到字节上限后丢弃了内容。
type Line struct {
	Text      string
	Truncated bool
}

type lineSlot struct {
	data      [MaxLineBytes]byte
	length    int
	truncated bool
	order     uint64
}

// 诊断优先级取决于留下的可见字；排版空白和孤立零宽符照常进入合并环。
func (line *lineSlot) hasVisibleText() bool {
	return bytes.IndexFunc(line.data[:line.length], func(r rune) bool {
		return !unicode.IsSpace(r) && uniseg.StringWidth(string(r)) > 0
	}) >= 0
}

// Buffer 由宿主为每个任务持有。零值可用,同一实例的读写由宿主串行化。
// 两条流各有分帧状态,共享完成行的额度,默认使用 6 个完成行槽与 2 个流槽;明细窗口扩为 30 个完成行槽。
type Buffer struct {
	diagnostics []lineSlot // #103:独立保留最近六条 stderr,正文与明细按行序号去重。
	errNext     int
	complete    []lineSlot
	streams     [2]framer
	next        int
	count       int
	order       uint64
}

// Write 消费借用的数据,只复制有界的行前缀,不保留调用者的切片。
func (b *Buffer) Write(stream Stream, data []byte) {
	f := &b.streams[stream]
	for _, c := range data {
		f.writeByte(b, c)
	}
}

// End 在流关闭时将不完整的 UTF-8 结尾视为无效字节。无需补换行。
func (b *Buffer) End(stream Stream) {
	b.streams[stream].endUTF8(b)
}

// NewDetailBuffer 为支持 Ctrl+O 的命令保留同一份最近 30 行明细(#103)。
func NewDetailBuffer() *Buffer {
	return &Buffer{complete: make([]lineSlot, detailLines), diagnostics: make([]lineSlot, completedLines)}
}

func (b *Buffer) commit(f *framer) {
	if b.complete == nil {
		b.complete = make([]lineSlot, completedLines)
	}
	b.order++
	dst := &b.complete[b.next]
	copy(dst.data[:], f.line.data[:f.line.length])
	dst.length, dst.truncated, dst.order = f.line.length, f.line.truncated, b.order
	b.next = (b.next + 1) % len(b.complete)
	b.count = min(b.count+1, len(b.complete))
	if len(b.diagnostics) > 0 && f == &b.streams[Stderr] && dst.hasVisibleText() {
		err := &b.diagnostics[b.errNext]
		copy(err.data[:], dst.data[:dst.length])
		err.length, err.order, err.truncated = dst.length, dst.order, dst.truncated
		b.errNext = (b.errNext + 1) % len(b.diagnostics)
	}
	f.resetLine()
}

// Snapshot 按最近一次可见更新的顺序取末行,包括两个流的实时未完成行。
// 只复制返回的行,快照可在释放宿主锁后渲染或保留至下一帧。
func (b *Buffer) Snapshot(maxLines int) []Line {
	if maxLines <= 0 {
		return nil
	}
	var slots [detailLines + 2]*lineSlot
	recent := b.recentSlots(&slots)
	return snapshotLines(recent[max(0, len(recent)-maxLines):])
}

func (b *Buffer) recentSlots(slots *[detailLines + 2]*lineSlot) []*lineSlot {
	n := b.count
	for i := range n {
		slots[i] = &b.complete[(b.next+len(b.complete)-b.count+i)%len(b.complete)]
	}
	for i := range b.streams {
		line := &b.streams[i].line
		if line.order == 0 {
			continue
		}
		at := n
		for at > 0 && slots[at-1].order > line.order {
			slots[at] = slots[at-1]
			at--
		}
		slots[at] = line
		n++
	}
	return slots[:n]
}

// FailureSnapshot 先为真实诊断保留至多六个位置,再以最近的合并输出补足。
// 同一行用跨流唯一序号识别;短 stderr 留下的空间仍可显示 stdout 上下文。
func (b *Buffer) FailureSnapshot(limit int) []Line {
	if limit <= 0 {
		return nil
	}
	var slots [detailLines + 2]*lineSlot
	recent := b.recentSlots(&slots)
	limit = min(limit, detailLines)
	chosen := make(map[uint64]*lineSlot, limit)
	if line := &b.streams[Stderr].line; line.hasVisibleText() {
		chosen[line.order] = line
	}
	for i := range len(b.diagnostics) {
		if len(chosen) >= min(limit, completedLines) {
			break
		}
		line := &b.diagnostics[(b.errNext+len(b.diagnostics)-1-i)%len(b.diagnostics)]
		if line.order != 0 {
			chosen[line.order] = line
		}
	}
	for i := len(recent) - 1; i >= 0 && len(chosen) < limit; i-- {
		chosen[recent[i].order] = recent[i]
	}
	ordered := make([]*lineSlot, 0, len(chosen))
	for _, line := range chosen {
		ordered = append(ordered, line)
	}
	slices.SortFunc(ordered, func(a, b *lineSlot) int { return cmp.Compare(a.order, b.order) })
	return snapshotLines(ordered)
}

func snapshotLines(slots []*lineSlot) []Line {
	if len(slots) == 0 {
		return nil
	}
	rows := make([]Line, 0, len(slots))
	for _, slot := range slots {
		rows = append(rows, Line{Text: string(slot.data[:slot.length]), Truncated: slot.truncated})
	}
	return rows
}
