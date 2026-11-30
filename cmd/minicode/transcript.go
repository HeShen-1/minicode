// transcript.go — 固定布局下跟踪输出位置,并保留全部输出供 PageUp/PageDown 回看。
// ANSI 滚动区自己处理溢出滚动,我们只在内容少时把下一段输出放在 header 下方;
// 所有 TTY 输出经 trans.writer() 写出,按 \n 推进 row 并存块,越界后夹在区底。
//
// #34:真值是 blocks([]*tblock),lines 只是「每块原文」的兼容镜像——回看与
// 工具行改写都走块,折行在渲染时按宽度算。绝对行号会随物理折行漂移,块 ID 不会。
package main

import (
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/HeShen-1/minicode/internal/tui"
)

type transcript struct {
	mu          sync.Mutex // agent 写行 / 读循环展开工具行 / 回看重画共用
	out         io.Writer
	top, bottom int
	row         int       // 下一段输出的绝对行号(1 基)
	lines       []string  // 兼容镜像:每块的未截断原文(供既有断言/回看读取)
	blocks      []*tblock // 真值:逻辑输出块(id + 原文 + 折行缓存)
	nextID      blockID   // 自增块 ID,删除/插入后依旧唯一
	width       int       // 最近一次渲染宽度;折行与 row 估算都用它
	open        bool      // 末行尚未收到 \n(下一段要接在它后面)
	pending     bool      // 屏上 row 这一行是上次追加留下的空行(#65 锚定,见 transcript_anchor.go)
	anchored    bool      // 固定布局:追加按账本绝对定位;line-mode 沿光标写(屏上还有不经账本的输出)
	offset      int       // 0 = 实时;>0 = 向上回看的「视觉行」数
	frame       *screen   // 单一输出管线的帧同步(#37);nil = 不加帧
}

// SetFrame 接上帧同步(#37)。整块重绘时由它包裹 ?2026h/l,流式正文不裹。
func (t *transcript) SetFrame(s *screen) {
	t.mu.Lock()
	t.frame = s
	t.mu.Unlock()
}

func newTranscript(out io.Writer, top, bottom int) *transcript {
	return &transcript{out: out, top: top, bottom: bottom, row: top, width: 80}
}

// writer 包一层:记录写入的块,推进当前行。
func (t *transcript) writer() io.Writer { return transWriter{t} }

type transWriter struct{ t *transcript }

func (w transWriter) Write(p []byte) (int, error) {
	t := w.t
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.offset > 0 { // 回看中:只记账不写屏,免得新输出糊在历史视图上;回实时时按账本重画
		t.recordLocked(string(p))
		return len(p), nil
	}
	if pre := t.anchorLocked(); pre != "" { // #65:追加前锚定,不依赖光标停在哪
		fmt.Fprint(t.out, pre)
	}
	written, err := t.out.Write(p)
	if written > 0 {
		t.recordLocked(string(p[:written]))
		t.pending = !t.open
	}
	return written, err
}

// newBlockLocked 追加一个块并同步兼容镜像。调用方持锁。
func (t *transcript) newBlockLocked(raw string) blockID {
	id := t.nextID
	t.nextID++
	t.blocks = append(t.blocks, newBlock(id, raw))
	t.lines = append(t.lines, raw)
	return id
}

// insertBlockAtLocked 在 idx 处插入块(工具明细展开用)。调用方持锁。
func (t *transcript) insertBlockAtLocked(idx int, raw string) blockID {
	id := t.nextID
	t.nextID++
	if idx < 0 {
		idx = 0
	}
	if idx > len(t.blocks) {
		idx = len(t.blocks)
	}
	b := newBlock(id, raw)
	t.blocks = append(t.blocks, nil)
	copy(t.blocks[idx+1:], t.blocks[idx:])
	t.blocks[idx] = b
	t.lines = append(t.lines, "")
	copy(t.lines[idx+1:], t.lines[idx:])
	t.lines[idx] = raw
	return id
}

// blockIndex 按 ID 找块下标;找不到返回 -1。调用方持锁。
func (t *transcript) blockIndex(id blockID) int {
	for i, b := range t.blocks {
		if b.id == id {
			return i
		}
	}
	return -1
}

// blockByID 按 ID 取块。调用方持锁。
func (t *transcript) blockByID(id blockID) *tblock {
	if i := t.blockIndex(id); i >= 0 {
		return t.blocks[i]
	}
	return nil
}

// lastIDs 取末尾 n 个块的 ID(#65 欢迎字标):横幅写进 transcript 后记下,
// 首问提交时按 ID 收起,后续块的 ID 不受影响。
func (t *transcript) lastIDs(n int) []blockID {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n <= 0 || n > len(t.blocks) {
		n = len(t.blocks)
		if n < 0 {
			n = 0
		}
	}
	ids := make([]blockID, 0, n)
	for _, b := range t.blocks[len(t.blocks)-n:] {
		ids = append(ids, b.id)
	}
	return ids
}

// totalRowsLocked 当前宽度下所有块的视觉行总数。调用方持锁。
func (t *transcript) totalRowsLocked() int {
	n := 0
	for _, b := range t.blocks {
		n += len(b.rows(t.width))
	}
	return n
}

// moveRowLocked 以视觉行重算下一段输出位置并夹在区底。调用方持锁。
func (t *transcript) moveRowLocked() {
	t.row = t.top + t.totalRowsLocked()
	if t.row > t.bottom {
		t.row = t.bottom
	}
}

// recordLocked 把一块输出拆行存成块,并按视觉行数推进 row。调用方持锁。
func (t *transcript) recordLocked(s string) {
	endsNL := strings.HasSuffix(s, "\n")
	parts := strings.Split(s, "\n")
	if endsNL {
		parts = parts[:len(parts)-1] // 末尾 \n 的空段不是新行
	}
	for i, part := range parts {
		if i == 0 && t.open && len(t.blocks) > 0 {
			b := t.blocks[len(t.blocks)-1]
			b.setRaw(b.raw + part)
			t.lines[len(t.lines)-1] = b.raw
		} else {
			t.newBlockLocked(part)
		}
	}
	t.open = !endsNL && len(s) > 0
	t.moveRowLocked()
}

// writeLines 把整行写进 transcript(横幅/回显用),等价于 Fprintln 到 writer。
func (t *transcript) writeLines(lines []string) {
	for _, l := range lines {
		fmt.Fprintln(t.writer(), l)
	}
}

// gap 在 transcript 末尾补一个空行(回合分块间距);末行已经空了就不重复补。
// 只给富主题的回合排版用,plain/line-mode 不调用,历史字节不变。
func (t *transcript) gap() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.blocks) == 0 || strings.TrimSpace(tui.Strip(t.blocks[len(t.blocks)-1].raw)) == "" {
		return
	}
	if t.offset == 0 { // 回看中不写屏,只记账(#65;光标可能被底栏画走,先归位)
		if t.anchored && !t.open {
			fmt.Fprint(t.out, at(t.row, 1))
		}
		fmt.Fprint(t.out, "\n")
	}
	t.recordLocked("\n")
	t.pending = true
}

// addLine 追加一整块并返回块 ID(v3 工具实时行:先落后改)。
// 不再按宽度截断——原文全存,渲染时才折行;回看看到的是同一份内容(#34)。
func (t *transcript) addLine(s string, width int) blockID {
	t.mu.Lock()
	defer t.mu.Unlock()
	if width > 0 {
		t.width = width
	}
	return t.appendLiveLocked(s) // #65:回看中只记账;在屏上先锚定再写
}

// updateBlock 按块 ID 原地改写文本;屏上可见时重画该块的视觉行,不可见就等回看。
// 工具行完成时调它。块变短/变长或宽度变化时行数会漂,后续块的视觉行要整体
// 上移/下移——这种情况放弃局部改写,直接整区重画(#34 不残留旧行)。
func (t *transcript) updateBlock(id blockID, s string, width int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.updateBlockLocked(id, s, width)
}

// updateBlockLocked 持锁本体(流式正文也走这里,#65)。调用方持锁。
func (t *transcript) updateBlockLocked(id blockID, s string, width int) {
	b := t.blockByID(id)
	if b == nil {
		return
	}
	oldWidth, oldRows := t.width, len(b.rows(t.width))
	if width > 0 {
		t.width = width
	}
	b.setRaw(s)
	if i := t.blockIndex(id); i >= 0 {
		t.lines[i] = s
	}
	t.moveRowLocked()
	if t.offset > 0 { // 回看中:只改账本,屏幕等回到实时再重画
		return
	}
	if oldWidth != t.width || oldRows != len(b.rows(t.width)) {
		t.repaintLocked(t.width)
		return
	}
	// #65:刚追加过(底行还是空行)时账本行在屏上整体上移一行,不能按贴满一屏算。
	shown := t.visible()
	if t.pending && t.totalRowsLocked() >= shown {
		shown--
	}
	// 坐标换算:blockStartRow 是「全部视觉行」中的内容下标,贴底实时视图只显示
	// 末尾 visible 行——先减去被顶出屏幕的行数才是屏幕行(与 reflow 的 topIdx
	// 同一公式)。评审修复:此前拿内容下标当屏幕行,溢出一屏后收口 0 字节写出、
	// running 行永久滞留,顶部块还会盖掉实时视图。
	start := t.blockStartRow(id) - max(0, t.totalRowsLocked()-shown)
	if start < 0 {
		// 块头在视口上方(超长块跨视口):局部改写无从下手,整区重画保真。
		t.repaintLocked(t.width)
		return
	}
	if start >= shown {
		return // 整块在视口下方(非贴底态):不可见,等重画
	}
	for i, r := range b.rows(t.width) {
		rr := start + i
		if rr >= shown {
			break
		}
		fmt.Fprint(t.out, clearRow(t.top+rr)+r)
	}
	fmt.Fprint(t.out, at(t.row, 1))
}

// blockStartRow 块的首个视觉行在「全部视觉行」中的下标;找不到返回 -1。调用方持锁。
func (t *transcript) blockStartRow(id blockID) int {
	idx := t.blockIndex(id)
	if idx < 0 {
		return -1
	}
	n := 0
	for i := 0; i < idx; i++ {
		n += len(t.blocks[i].rows(t.width))
	}
	return n
}

// insertBlocksAfter 在锚点块之后插入若干明细块,返回它们的 ID(工具 Ctrl-O 展开)。
func (t *transcript) insertBlocksAfter(id blockID, texts []string) []blockID {
	if len(texts) == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	idx := t.blockIndex(id)
	if idx < 0 {
		return nil
	}
	ids := make([]blockID, 0, len(texts))
	for i, tx := range texts {
		ids = append(ids, t.insertBlockAtLocked(idx+1+i, tx))
	}
	t.moveRowLocked()
	return ids
}

// removeBlocks 按 ID 删除块(工具 Ctrl-O 收起、转轮收口)。自身加锁。
// 删除会改变后续块的视觉行位置,只改账本会把旧内容留在屏上(#38 实测残行),
// 所以删完在实时态下整区重画;回看中(offset>0)等回实时再画。
func (t *transcript) removeBlocks(ids []blockID) {
	if len(ids) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	kill := make(map[blockID]bool, len(ids))
	for _, id := range ids {
		kill[id] = true
	}
	blocks := t.blocks[:0]
	lines := t.lines[:0]
	for i, b := range t.blocks {
		if kill[b.id] {
			continue
		}
		blocks = append(blocks, b)
		lines = append(lines, t.lines[i])
	}
	t.blocks, t.lines = blocks, lines
	t.open = false // 末块可能被删:下一段输出从新块起,别粘到别的块尾
	t.moveRowLocked()
	if t.offset == 0 {
		t.repaintLocked(t.width)
	}
}

// repaint 把当前视图整块重画到滚动区(展开/收起后行号会移动)。
func (t *transcript) repaint(width int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.repaintLocked(width)
}

// repaintAbove 只重画当前视图中模态之上的那一段(#65):权限模态占住底栏
// 上方若干行时,正文的下面几行不画,免得最后一条工具行被模态盖住。
// 视图窗口/offset/账本都不变——只截断这一帧写出的行,之后正常 repaint 复原。
func (t *transcript) repaintAbove(width, bottom int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if bottom <= t.top || bottom >= t.bottom {
		return
	}
	if t.frame != nil {
		t.frame.BeginFrame()
		defer t.frame.EndFrame()
	}
	if width > 0 {
		t.width = width
	}
	var sb strings.Builder
	view := t.viewLocked(width)
	for i, r := range view {
		if t.top+i > bottom {
			break
		}
		sb.WriteString(clearRow(t.top + i))
		sb.WriteString(r)
	}
	row := t.row
	if row > bottom {
		row = bottom
	}
	sb.WriteString(at(row, 1))
	fmt.Fprint(t.out, sb.String())
	t.pending = false
}

// repaintLocked 持锁版:清整个滚动区再画当前视图,顺带把光标归位到下一段
// 输出行。锁序恒为 trans.mu → screen.mu(帧),与 writer 路径一致。
func (t *transcript) repaintLocked(width int) {
	if t.frame != nil {
		t.frame.BeginFrame()
		defer t.frame.EndFrame()
	}
	if width > 0 {
		t.width = width
	}
	var sb strings.Builder
	for i, r := range t.viewLocked(width) {
		sb.WriteString(clearRow(t.top + i))
		sb.WriteString(r)
	}
	sb.WriteString(at(t.row, 1))
	fmt.Fprint(t.out, sb.String())
	t.pending = false // 整区按账本重画:底行(若贴底)显示的是最后一个块
}

func (t *transcript) advance(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.row += n
	if t.row > t.bottom {
		t.row = t.bottom
	}
}

// seek 把光标移到下一段输出的起点。
func (t *transcript) seek() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return at(t.row, 1)
}

// reset 重置到区顶(/new 清屏后)。
func (t *transcript) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.row, t.blocks, t.lines, t.open, t.offset, t.pending = t.top, nil, nil, false, 0, false
}

// reflow 改窗后的重折(#35):换宽重折 + 换区几何一步到位。回看中
// (offset>0)锚定「当前视图顶部所在的块 + 块内视觉行」——同一个 offset
// 在新宽度下会指向不同内容(行数变了),按锚点重算 offset 才不跳位。
func (t *transcript) reflow(width, top, bottom int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if top <= 0 || bottom < top {
		return
	}
	// 1. 旧宽下定位当前视图顶行属于哪块(仅回看中需要锚;实时态贴底不动)。
	anchorBlock, anchorRow, anchored := -1, 0, false
	if t.offset > 0 && len(t.blocks) > 0 {
		flat := t.flatRowsLocked(t.width)
		topIdx := len(flat) - t.offset - t.visible()
		if topIdx < 0 {
			topIdx = 0
		}
		acc := 0
		for i, b := range t.blocks {
			n := len(b.rows(t.width))
			if topIdx < acc+n {
				anchorBlock, anchorRow, anchored = i, topIdx-acc, true
				break
			}
			acc += n
		}
		if !anchored { // 顶行越界(内容刚好被删空):退回实时
			t.offset = 0
		}
	}
	// 2. 换宽换区。
	if width > 0 {
		t.width = width
	}
	t.top, t.bottom = top, bottom
	// 3. 新宽下按锚重算 offset;实时态保持 0。
	if anchored {
		acc, start := 0, 0
		for i, b := range t.blocks {
			n := len(b.rows(t.width))
			if i == anchorBlock {
				start = acc + anchorRow
				break
			}
			acc += n
		}
		flat := t.flatRowsLocked(t.width)
		t.offset = len(flat) - start - t.visible()
		if maxBack := len(flat) - t.visible(); t.offset > maxBack {
			t.offset = maxBack
		}
		if t.offset < 0 {
			t.offset = 0
		}
	}
	t.moveRowLocked()
}

// visible 滚动区可见行数。
func (t *transcript) visible() int { return t.bottom - t.top + 1 }

// scrollBy 向上(delta<0)/向下(delta>0)翻整屏,夹在 [0, 可回看上限]。
func (t *transcript) scrollBy(delta int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	max := t.totalRowsLocked() - t.visible()
	if max < 0 {
		max = 0
	}
	t.offset += -delta * (t.visible() - 1) // 上翻一屏 = offset 增加(视觉行)
	if t.offset < 0 {
		t.offset = 0
	}
	if t.offset > max {
		t.offset = max
	}
	t.pending = false // 回看视图随后由调用方整区重画
}

// scrollLines 按视觉行滚动(鼠标滚轮):lines<0 上翻(offset 增),>0 下翻,
// 两端夹紧。与 scrollBy 同一把锁,语义一致只是单位不同。
func (t *transcript) scrollLines(lines int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	max := t.totalRowsLocked() - t.visible()
	if max < 0 {
		max = 0
	}
	t.offset -= lines
	if t.offset < 0 {
		t.offset = 0
	}
	if t.offset > max {
		t.offset = max
	}
	t.pending = false // 回看视图随后由调用方整区重画
}

// live 回到底部(一打字就调用)。
func (t *transcript) live() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.offset = 0
	t.pending = false // 回到实时随后由调用方整区重画
}

// view 当前应显示在滚动区的视觉行(不足补空)。
func (t *transcript) view(width int) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.viewLocked(width)
}

// flatRowsLocked 当前宽度下把所有块折成的视觉行拉平。调用方持锁。
func (t *transcript) flatRowsLocked(width int) []string {
	if width > 0 {
		t.width = width
	}
	var flat []string
	for _, b := range t.blocks {
		flat = append(flat, b.rows(t.width)...)
	}
	return flat
}

func (t *transcript) viewLocked(width int) []string {
	n := t.visible()
	flat := t.flatRowsLocked(width)
	end := len(flat) - t.offset
	if end > len(flat) {
		end = len(flat)
	}
	if end < 0 {
		end = 0
	}
	start := end - n
	if start < 0 {
		start = 0
		end = start + n
		if end > len(flat) {
			end = len(flat)
		}
	}
	rows := make([]string, 0, n)
	rows = append(rows, flat[start:end]...)
	for len(rows) < n {
		rows = append(rows, "")
	}
	return rows
}
