// Package tailbox 为命令工具卡提供有界输出快照和纯行渲染(#101, ADR-0001)。
package tailbox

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

// Buffer 由宿主为每个任务持有。零值可用,同一实例的读写由宿主串行化。
// 两条流各有分帧状态,共享完成行的额度,默认使用 6 个完成行槽与 2 个流槽;明细窗口扩为 30 个完成行槽。
type Buffer struct {
	complete []lineSlot
	streams  [2]framer
	next     int
	count    int
	order    uint64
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
func NewDetailBuffer() *Buffer { return &Buffer{complete: make([]lineSlot, detailLines)} }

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
	f.resetLine()
}

// Snapshot 按最近一次可见更新的顺序取末行,包括两个流的实时未完成行。
// 只复制返回的行,快照可在释放宿主锁后渲染或保留至下一帧。
func (b *Buffer) Snapshot(maxLines int) []Line {
	if maxLines <= 0 {
		return nil
	}
	var slots [detailLines + 2]*lineSlot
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
	if n == 0 {
		return nil
	}
	rows := make([]Line, 0, min(n, maxLines))
	for _, slot := range slots[max(0, n-maxLines):n] {
		rows = append(rows, Line{Text: string(slot.data[:slot.length]), Truncated: slot.truncated})
	}
	return rows
}
