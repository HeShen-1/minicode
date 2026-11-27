// transcript_anchor.go — transcript 追加输出的锚定与流式段落(#65)。
//
// 追加一行(正文、工具行、转轮、回显)以前直接写在终端光标所在处,前提是
// 光标停在「下一行输出」的位置。两种常见局面打破这个前提,输出于是写错地方:
//
//   - 光标在底栏:输入框、草稿行、权限模态画完都把光标留在底部保留区。排队
//     回合与后台注入回合不重画输入框就开转轮,「✦ 思考中…」顺着光标写进输入行
//     (2026-11-27 布局复审实机帧);每个回合开头的转轮与首条工具行同样先落进
//     输入框,要等模态或框重画才被盖掉。
//   - 满屏后的原地改写:updateBlock / repaintLocked 收尾用 at(t.row, 1) 归位,
//     内容贴底时 t.row 被夹在区底,那一行正显示着最后一个块。下一条追加直接
//     盖掉它:连续工具行里上一条的完成行被下一条运行行覆盖(短行留尾巴),
//     纯文字回合里用户自己的提问被回答首行顶掉。
//
// 修法:追加前先锚定(anchorLocked)。pending 记录「屏上 t.row 这一行是上一次
// 追加后留下的空行」;不是的话,内容贴底就先滚出一行(底行显示着账本里的块,
// 不能盖),不贴底就清掉可能的残影。回看中(offset>0)只记账不写屏,回到实时
// 按账本重画。
package main

import "fmt"

// setAnchored 切换追加口径(#65):固定布局下按账本绝对定位(输入框/模态画完
// 光标会留在底栏,原地改写后底行也不再是空行);line-mode 的屏上还有不经账本
// 的输出(斜杠命令、状态行),只能沿光标写,保持历史行为。
func (t *transcript) setAnchored(on bool) {
	t.mu.Lock()
	t.anchored, t.pending = on, false
	t.mu.Unlock()
}

// anchorLocked 返回追加前要先写出的定位序列(调用方持锁)。空串 = 接着写。
func (t *transcript) anchorLocked() string {
	if t.open || !t.anchored { // 末行是半截输出:接着行尾写;line-mode:沿光标
		return ""
	}
	if t.pending { // 屏上这一行是上次追加留下的空行,光标可能被底栏画走了
		return at(t.row, 1)
	}
	if t.totalRowsLocked() >= t.visible() { // 贴底:底行还显示着最后一个块
		return at(t.bottom, 1) + "\n"
	}
	return clearRow(t.row)
}

// appendLiveLocked 把一整行追加到屏上并返回它的块 ID:回看中只记账;在屏上
// 先锚定。addLine 与流式段落的各行共用。调用方持锁。
func (t *transcript) appendLiveLocked(s string) blockID {
	if t.open { // 末行是半截输出:先换行,别把整行粘上去(回看中只改账本)
		if t.offset == 0 {
			fmt.Fprint(t.out, "\n")
		}
		t.open, t.pending = false, true // 换行后光标落在空行上
	}
	if t.offset == 0 {
		fmt.Fprint(t.out, t.anchorLocked())
		fmt.Fprintln(t.out, s)
	}
	t.pending = true
	id := t.newBlockLocked(s)
	t.moveRowLocked()
	return id
}

// has 报告块是否还在账本里(被撤掉 / 清屏之后就不在)。
func (t *transcript) has(id blockID) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.blockByID(id) != nil
}

// dropBlock 只把一个块从账本里撤掉,不写屏:给「布局不在时收口的工具行」用。
// 那时历史行已经由调用方打进同一个 transcript,原来的块再留着就是两行;
// transcript 此刻不在屏上,无需重画(布局回来时整体重画)。
func (t *transcript) dropBlock(id blockID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	idx := t.blockIndex(id)
	if idx < 0 {
		return
	}
	t.blocks = append(t.blocks[:idx], t.blocks[idx+1:]...)
	t.lines = append(t.lines[:idx], t.lines[idx+1:]...)
	t.open = false // 末块可能被撤:下一段输出从新块起,别粘到别的块尾
	t.moveRowLocked()
}

// streamStart 开一个流式段落(#65 流式首段):rows 追加成块,返回首块 ID 与行数。
func (t *transcript) streamStart(rows []string, width int) (blockID, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if width > 0 {
		t.width = width
	}
	first := blockID(-1)
	for i, r := range rows {
		id := t.appendLiveLocked(r)
		if i == 0 {
			first = id
		}
	}
	return first, len(rows)
}

// streamRewrite 把流式段落(firstID 起 n 块)改写成 rows,返回段落新的
// (首块 ID, 行数);行数为 0 表示段落在账本里已经没有块(首块 ID 无意义),
// 调用方应当作「没有开画的段」,下次有可见行时重新开段——否则会对着一个
// 不存在的 ID 一遍遍追加。
//
// 段落在账本尾部且行数不减时走增量:没变的块不动,变了的块原地改写(同
// updateBlock 的局部重画),多出来的行照常锚定追加——终端一帧只收到变化的
// 那一两行。其余情形(段落在中间、行数变少)直接改账本再整区重画。
func (t *transcript) streamRewrite(firstID blockID, n int, rows []string, width int) (blockID, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if width > 0 {
		t.width = width
	}
	idx := t.blockIndex(firstID)
	if idx < 0 { // 段落的块已不在账本里(/new 清屏等):退化为追加
		first := blockID(-1)
		for i, r := range rows {
			id := t.appendLiveLocked(r)
			if i == 0 {
				first = id
			}
		}
		return first, len(rows)
	}
	if idx+n == len(t.blocks) && len(rows) >= n {
		for i := 0; i < n; i++ {
			if b := t.blocks[idx+i]; b.raw != rows[i] {
				t.updateBlockLocked(b.id, rows[i], 0)
			}
		}
		for _, r := range rows[n:] {
			t.appendLiveLocked(r)
		}
		return firstID, len(rows)
	}
	keep := min(n, len(rows))
	for i := 0; i < keep; i++ {
		b := t.blocks[idx+i]
		b.setRaw(rows[i])
		t.lines[idx+i] = rows[i]
	}
	if len(rows) < n { // 行数变少:删掉多余的块
		t.blocks = append(t.blocks[:idx+len(rows)], t.blocks[idx+n:]...)
		t.lines = append(t.lines[:idx+len(rows)], t.lines[idx+n:]...)
	} else { // 行数变多且段落在中间:紧随段落插入
		for i := n; i < len(rows); i++ {
			t.insertBlockAtLocked(idx+i, rows[i])
		}
	}
	t.moveRowLocked()
	if t.offset == 0 {
		t.repaintLocked(t.width)
	}
	if len(rows) == 0 {
		return -1, 0
	}
	return t.blocks[idx].id, len(rows)
}

// streamDrop 只把流式段落从账本里去掉,不写屏:改窗缩到 line-mode 后停画,
// 没画完的半段随整段在收尾时重新输出,不丢不重。
func (t *transcript) streamDrop(firstID blockID, n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	idx := t.blockIndex(firstID)
	if idx < 0 {
		return
	}
	end := min(idx+n, len(t.blocks))
	t.blocks = append(t.blocks[:idx], t.blocks[end:]...)
	t.lines = append(t.lines[:idx], t.lines[end:]...)
	t.open = false
	t.moveRowLocked()
}
