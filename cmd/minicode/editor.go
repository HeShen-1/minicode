// editor.go — 输入编辑缓冲与软换行布局(v3 输入编辑器,#34)。
//
// 光标是 rune 下标(0..len),不是显示列:宽字符、中文、粘贴块都按 rune 计,
// 显示列只在布局时用 uniseg 折算。布局把缓冲折成物理行,并把光标映射到
// (行, 显示列),渲染层不再假设「光标永远在末尾」。
package main

import (
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
)

// editBuffer 是输入缓冲:runes + 光标。所有编辑方法都夹取光标,
// 空缓冲/越界游标不会 panic。
type editBuffer struct {
	runes []rune
	cur   int

	// #40 粘贴折叠:chips 把占位码位映射到完整原文。runes 里一个 chip 只占
	// 一个 rune,于是光标移动/删除天然原子;Text 展开成原文,View 展开成标签。
	chips       map[rune]pasteChip
	nextChipNum int

	// #45 撤销/重做:每次「改动」前存一份快照(含折叠块),步数上限 100。
	undoStack, redoStack []editSnapshot
	suppressUndo         bool
}

// editSnapshot 撤销栈里的一份完整编辑态。
type editSnapshot struct {
	runes       []rune
	cur         int
	chips       map[rune]pasteChip
	nextChipNum int
}

const undoLimit = 100

// snapshot 在一次改动前调用(undo/redo 自身不记)。
func (b *editBuffer) snapshot() {
	if b.suppressUndo {
		return
	}
	s := editSnapshot{
		runes:       append([]rune(nil), b.runes...),
		cur:         b.cur,
		nextChipNum: b.nextChipNum,
	}
	if len(b.chips) > 0 {
		s.chips = make(map[rune]pasteChip, len(b.chips))
		for k, v := range b.chips {
			s.chips[k] = v
		}
	}
	b.undoStack = append(b.undoStack, s)
	if len(b.undoStack) > undoLimit {
		b.undoStack = b.undoStack[len(b.undoStack)-undoLimit:]
	}
	b.redoStack = nil
}

// currentSnapshot 把当前态做成快照(用于 redo 栈)。
func (b *editBuffer) currentSnapshot() editSnapshot {
	s := editSnapshot{
		runes:       append([]rune(nil), b.runes...),
		cur:         b.cur,
		nextChipNum: b.nextChipNum,
	}
	if len(b.chips) > 0 {
		s.chips = make(map[rune]pasteChip, len(b.chips))
		for k, v := range b.chips {
			s.chips[k] = v
		}
	}
	return s
}

func (b *editBuffer) applySnapshot(s editSnapshot) {
	b.runes, b.cur = append([]rune(nil), s.runes...), s.cur
	b.chips, b.nextChipNum = s.chips, s.nextChipNum
}

// Undo/Redo #45:整块还原(打字/删词/换行/折叠块/外部编辑器替换各是一步)。
func (b *editBuffer) Undo() bool {
	if len(b.undoStack) == 0 {
		return false
	}
	b.suppressUndo = true
	b.redoStack = append(b.redoStack, b.currentSnapshot())
	s := b.undoStack[len(b.undoStack)-1]
	b.undoStack = b.undoStack[:len(b.undoStack)-1]
	b.applySnapshot(s)
	b.suppressUndo = false
	return true
}

func (b *editBuffer) Redo() bool {
	if len(b.redoStack) == 0 {
		return false
	}
	b.suppressUndo = true
	b.undoStack = append(b.undoStack, b.currentSnapshot())
	s := b.redoStack[len(b.redoStack)-1]
	b.redoStack = b.redoStack[:len(b.redoStack)-1]
	b.applySnapshot(s)
	b.suppressUndo = false
	return true
}

func (b *editBuffer) Text() string {
	if len(b.chips) == 0 {
		return string(b.runes)
	}
	var sb strings.Builder
	for _, r := range b.runes {
		if c, ok := b.chips[r]; ok {
			sb.WriteString(c.text)
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// View 返回屏幕展示形态(折叠块展开成 chip 标签)与对应的光标位置。
// 光标是 buffer 的 rune 下标,展示文本把占位 rune 换成多 rune 标签后,
// 光标要按同样的展开折算,渲染层才不会把光标画错列。
func (b *editBuffer) View() (string, int) {
	displayCur := 0
	if len(b.chips) == 0 {
		return string(b.runes), b.cur
	}
	var sb strings.Builder
	for i, r := range b.runes {
		if i == b.cur {
			displayCur = utf8.RuneCountInString(sb.String())
		}
		if c, ok := b.chips[r]; ok {
			sb.WriteString(c.label())
		} else {
			sb.WriteRune(r)
		}
	}
	if b.cur >= len(b.runes) {
		displayCur = utf8.RuneCountInString(sb.String())
	}
	return sb.String(), displayCur
}

// addChip 在光标处插入一块折叠粘贴:占位 rune 进 runes,原文进 chips。
func (b *editBuffer) addChip(text string) pasteChip {
	b.snapshot() // #45:折叠块整体是一步撤销
	if b.chips == nil {
		b.chips = make(map[rune]pasteChip)
	}
	b.nextChipNum++
	marker := chipMarkerBase + rune(b.nextChipNum)
	chip := pasteChip{num: b.nextChipNum, text: text}
	b.chips[marker] = chip
	rs := make([]rune, 0, len(b.runes)+1)
	rs = append(rs, b.runes[:b.cur]...)
	rs = append(rs, marker)
	rs = append(rs, b.runes[b.cur:]...)
	b.runes = rs
	b.cur++
	return chip
}

// resetChips 缓冲整体换内容时(#40):编号重置,旧 chip 全弃。
func (b *editBuffer) resetChips() {
	b.chips = nil
	b.nextChipNum = 0
}

func (b *editBuffer) Len() int { return len(b.runes) }

func (b *editBuffer) Cursor() int { return b.cur }

// SetText 整块换缓冲(历史/搜索采用/主题重画);cur < 0 = 末尾。
func (b *editBuffer) SetText(s string, cur int) {
	b.snapshot()   // #45
	b.resetChips() // #40:整块换内容(历史/搜索)后粘贴编号从头计
	b.runes = []rune(s)
	if cur < 0 || cur > len(b.runes) {
		cur = len(b.runes)
	}
	b.cur = cur
}

// Clear 清空缓冲与光标。
func (b *editBuffer) Clear() {
	b.snapshot()   // #45
	b.resetChips() // #40:缓冲清空后粘贴块编号重置
	b.runes = b.runes[:0]
	b.cur = 0
}

// Insert 在光标处插入文本(可含 \n),光标落到插入文本之后。
func (b *editBuffer) Insert(s string) {
	rs := []rune(s)
	if len(rs) == 0 {
		return
	}
	b.snapshot() // #45
	out := make([]rune, 0, len(b.runes)+len(rs))
	out = append(out, b.runes[:b.cur]...)
	out = append(out, rs...)
	out = append(out, b.runes[b.cur:]...)
	b.runes = out
	b.cur += len(rs)
}

// Backspace 删光标前一个 rune。
func (b *editBuffer) Backspace() bool {
	if b.cur == 0 {
		return false
	}
	b.snapshot() // #45
	b.runes = append(b.runes[:b.cur-1], b.runes[b.cur:]...)
	b.cur--
	return true
}

// Delete 删光标下一个 rune(Ctrl-D 非空 / Delete 键)。
func (b *editBuffer) Delete() bool {
	if b.cur >= len(b.runes) {
		return false
	}
	b.snapshot() // #45
	b.runes = append(b.runes[:b.cur], b.runes[b.cur+1:]...)
	return true
}

// MoveLeft/Right 光标左右一 rune。
func (b *editBuffer) MoveLeft() bool {
	if b.cur == 0 {
		return false
	}
	b.cur--
	return true
}

func (b *editBuffer) MoveRight() bool {
	if b.cur >= len(b.runes) {
		return false
	}
	b.cur++
	return true
}

// lineStart/lineEnd 返回光标所在逻辑行(以 \n 分隔)的起止 rune 下标。
func (b *editBuffer) lineStart() int {
	for i := b.cur - 1; i >= 0; i-- {
		if b.runes[i] == '\n' {
			return i + 1
		}
	}
	return 0
}

func (b *editBuffer) lineEnd() int {
	for i := b.cur; i < len(b.runes); i++ {
		if b.runes[i] == '\n' {
			return i
		}
	}
	return len(b.runes)
}

// MoveHome/End 光标到逻辑行首/行尾(Home/End、Ctrl-A/E)。
func (b *editBuffer) MoveHome() bool {
	n := b.lineStart()
	if n == b.cur {
		return false
	}
	b.cur = n
	return true
}

func (b *editBuffer) MoveEnd() bool {
	n := b.lineEnd()
	if n == b.cur {
		return false
	}
	b.cur = n
	return true
}

// MoveVert 在多行缓冲里上下移动逻辑行,尽量保住列(按 rune 列,不是显示列;
// 软换行的视觉列由布局层负责)。返回是否真的动了——单行缓冲返回 false,
// 调用方据此把 ↑↓ 让给历史。
func (b *editBuffer) MoveVert(d int) bool {
	if !strings.ContainsRune(string(b.runes), '\n') {
		return false
	}
	start, end := b.lineStart(), b.lineEnd()
	col := b.cur - start
	if d < 0 {
		if start == 0 {
			return false
		}
		prevEnd := start - 1 // 上一个 \n
		prevStart := 0
		for i := prevEnd - 1; i >= 0; i-- {
			if b.runes[i] == '\n' {
				prevStart = i + 1
				break
			}
		}
		next := prevStart + col
		if next > prevEnd {
			next = prevEnd
		}
		b.cur = next
		return true
	}
	if end >= len(b.runes) {
		return false
	}
	nextStart := end + 1
	nextEnd := len(b.runes)
	for i := nextStart; i < len(b.runes); i++ {
		if b.runes[i] == '\n' {
			nextEnd = i
			break
		}
	}
	next := nextStart + col
	if next > nextEnd {
		next = nextEnd
	}
	b.cur = next
	return true
}

// KillToEnd 删光标到行尾(Ctrl-K)。
func (b *editBuffer) KillToEnd() bool {
	end := b.lineEnd()
	if end == b.cur {
		return false
	}
	b.snapshot() // #45
	b.runes = append(b.runes[:b.cur], b.runes[end:]...)
	return true
}

// KillToStart 删行首到光标(Ctrl-U),光标回到行首。
func (b *editBuffer) KillToStart() bool {
	start := b.lineStart()
	if start == b.cur {
		return false
	}
	b.snapshot() // #45
	b.runes = append(b.runes[:start], b.runes[b.cur:]...)
	b.cur = start
	return true
}

// KillWord 删光标前一个词(Ctrl-W):先跳过尾部空白,再删到上一个空白。
func (b *editBuffer) KillWord() bool {
	if b.cur == 0 {
		return false
	}
	b.snapshot() // #45
	i := b.cur
	for i > 0 && isSpaceRune(b.runes[i-1]) {
		i--
	}
	for i > 0 && !isSpaceRune(b.runes[i-1]) {
		i--
	}
	if i == b.cur {
		return false
	}
	b.runes = append(b.runes[:i], b.runes[b.cur:]...)
	b.cur = i
	return true
}

func isSpaceRune(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r'
}

// isWordRune 词内字符的轻量启发(#45):ASCII 字母数字下划线算词内,CJK/标点
// 按单字处理(中文没有空格,逐字词界比整段连成一词更符合直觉)。
func isWordRune(r rune) bool {
	return r == '_' ||
		(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// isCJK 常用中日韩表意文字(#45):中文没有空格,按单字词界处理。
func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0xF900 && r <= 0xFAFF)
}

func isWordish(r rune) bool { return isWordRune(r) || isCJK(r) }

// WordLeft/WordRight 光标左右移一词(Alt+B/F,#45):ASCII 整词,CJK 单字。
func (b *editBuffer) WordLeft() bool {
	i := b.cur
	for i > 0 && !isWordish(b.runes[i-1]) {
		i--
	}
	if i > 0 && isCJK(b.runes[i-1]) {
		i--
	} else {
		for i > 0 && isWordish(b.runes[i-1]) {
			i--
		}
	}
	if i == b.cur {
		return false
	}
	b.cur = i
	return true
}

func (b *editBuffer) WordRight() bool {
	i := b.cur
	for i < len(b.runes) && !isWordish(b.runes[i]) {
		i++
	}
	if i < len(b.runes) && isCJK(b.runes[i]) {
		i++
	} else {
		for i < len(b.runes) && isWordish(b.runes[i]) {
			i++
		}
	}
	if i == b.cur {
		return false
	}
	b.cur = i
	return true
}

// DeleteWordRight 删右侧一词(Alt+D,#45):目标位置复用 WordRight 的同一
// 规则(ASCII 整词、CJK 单字)——CJK 若按分隔符处理,「修复这个 bug」
// 光标在行首会一路吃到 bug 结尾(评审 P1)。
func (b *editBuffer) DeleteWordRight() bool {
	saved := b.cur
	moved := b.WordRight()
	dst := b.cur
	b.cur = saved
	if !moved {
		return false
	}
	b.snapshot() // #45
	b.runes = append(b.runes[:saved], b.runes[dst:]...)
	return true
}

// DeleteWordLeft 删左侧一词(Alt+Backspace,#45):目标位置复用 WordLeft,
// 保证删的区间与 Alt+B 跳的区间永远一致(CJK 单字,不再整段连删)。
func (b *editBuffer) DeleteWordLeft() bool {
	saved := b.cur
	moved := b.WordLeft()
	dst := b.cur
	b.cur = saved
	if !moved {
		return false
	}
	b.snapshot() // #45
	b.runes = append(b.runes[:dst], b.runes[saved:]...)
	b.cur = dst
	return true
}

// editRow 是布局后的一条物理行。prompt 标记该行以提示词字形开头,
// 渲染层据此给提示词上色;续行只有同宽缩进。
type editRow struct {
	text   string
	prompt bool
}

// editLayout 是软换行后的内容行 + 光标位置。
// curCol 是行内显示列(含提示词/缩进),0 基;空缓冲 = (0,0)。
type editLayout struct {
	rows   []editRow
	curRow int
	curCol int
}

// layoutEdit 把缓冲按显示宽折成物理行。折行按 grapheme 宽度算,宽字符不劈开;
// 首行前缀 = 提示词,逻辑行换行与软换行续行都用同宽空格缩进(极窄终端
// 退化为不缩进,给内容让位)。
func layoutEdit(th theme.Theme, inner int, text string, cur int) editLayout {
	rs := []rune(text)
	if cur < 0 || cur > len(rs) {
		cur = len(rs)
	}
	if inner < 1 {
		inner = 1
	}
	if len(rs) == 0 {
		return editLayout{rows: []editRow{{}}, curRow: 0, curCol: 0}
	}

	prompt := displayPrompt(th)
	pw := uniseg.StringWidth(prompt)
	if pw < 0 {
		pw = 0
	}
	indent := strings.Repeat(" ", pw)
	if inner-pw < 4 {
		indent = "" // 极窄:续行不缩进,内容占满
	}
	indentW := uniseg.StringWidth(indent)

	var rows []editRow
	var curText strings.Builder
	rowW := uniseg.StringWidth(prompt)
	rowPrompt := true
	curRow, curCol := 0, 0
	curSeen := false

	flush := func() {
		rows = append(rows, editRow{text: curText.String(), prompt: rowPrompt})
		curText.Reset()
		curText.WriteString(indent)
		rowW = indentW
		rowPrompt = false
	}
	record := func(i int) {
		if !curSeen && i == cur {
			curRow, curCol = len(rows), rowW
			curSeen = true
		}
	}

	curText.WriteString(prompt)
	record(0) // 光标在首字符前:落在提示词之后
	for i, r := range rs {
		if r == '\n' {
			record(i) // 光标在换行前 = 当前行尾
			flush()
			continue
		}
		w := uniseg.StringWidth(string(r))
		if w < 1 {
			w = 1
		}
		prefixW := uniseg.StringWidth(prompt)
		if !rowPrompt {
			prefixW = indentW
		}
		// 软换行:只在本行已有内容(超过前缀)时折,避免空前缀行无限折。
		if rowW+w > inner && rowW > prefixW {
			flush()
		}
		record(i) // 折行后光标跟随字符落到新行
		curText.WriteRune(r)
		rowW += w
	}
	record(len(rs))
	rows = append(rows, editRow{text: curText.String(), prompt: rowPrompt})
	if !curSeen {
		curRow, curCol = len(rows)-1, rowW
	}
	if curCol > inner {
		curCol = inner
	}
	return editLayout{rows: rows, curRow: curRow, curCol: curCol}
}
