package main

// vtscreen_test.go — 测试用的迷你终端(#65)。
//
// minicode 的固定布局靠绝对定位 + 滚动区 + 原地改写作画,正确与否取决于
// 「字节发出去之后屏上到底是什么」。只断言字节串看不出「写到了哪一行」:
// 回合开头的转轮写进输入框、满屏后下一条工具行盖掉上一条完成行,字节里都
// 是一次再正常不过的 Fprintln。这里实现够用的 VT100 子集(定位、擦行、
// 滚动区、自动换行、宽字符),把输出真正渲染成一张屏再断言。
//
// 不追求完整:OSC(标题、超链接)、SGR、私有序列(?2026/?1049/?25)一律忽略。
//
// LF 按真实 pty 的默认行规程(ONLCR)处理:换行同时回到列首。minicode 只写
// \n,靠终端补 CR;单元测试里接的是 bytes.Buffer,没有这层翻译,不补的话
// 接在半行后面的输出会错位到同一列。录下来的 pty 字节已经是 CRLF,再归位
// 一次结果不变。

import (
	"strconv"
	"strings"

	"github.com/rivo/uniseg"
)

type vtScreen struct {
	w, h           int
	cells          [][]string // 每格一个 grapheme cluster;宽字符的后半格为空串
	curRow, curCol int
	top, bottom    int // 滚动区(0 基,含两端)
	wrapPending    bool
	savedRow,
	savedCol int
}

func newVT(w, h int) *vtScreen {
	v := &vtScreen{w: w, h: h, bottom: h - 1, savedCol: -1}
	v.cells = make([][]string, h)
	for r := range v.cells {
		v.cells[r] = make([]string, w)
	}
	return v
}

// line 返回第 r 行(0 基)的可见文本,去掉右侧空白。
func (v *vtScreen) line(r int) string {
	var b strings.Builder
	for _, c := range v.cells[r] {
		b.WriteString(c)
	}
	return strings.TrimRight(b.String(), " ")
}

// text 返回整屏(逐行,去右侧空白)。
func (v *vtScreen) text() []string {
	out := make([]string, v.h)
	for r := range out {
		out[r] = v.line(r)
	}
	return out
}

// find 返回第一个含 s 的行号(0 基),没有返回 -1。
func (v *vtScreen) find(s string) int {
	for r, l := range v.text() {
		if strings.Contains(l, s) {
			return r
		}
	}
	return -1
}

func (v *vtScreen) clearRow(r int) {
	for c := range v.cells[r] {
		v.cells[r][c] = " "
	}
}

// scrollUp 滚动区内整体上移一行。
func (v *vtScreen) scrollUp() {
	for r := v.top; r < v.bottom; r++ {
		v.cells[r] = v.cells[r+1]
	}
	v.cells[v.bottom] = make([]string, v.w)
	for c := range v.cells[v.bottom] {
		v.cells[v.bottom][c] = " "
	}
}

func (v *vtScreen) lineFeed() {
	v.wrapPending = false
	switch {
	case v.curRow == v.bottom:
		v.scrollUp()
	case v.curRow < v.h-1:
		v.curRow++
	}
}

func (v *vtScreen) put(cluster string) {
	width := uniseg.StringWidth(cluster)
	if width < 1 {
		width = 1
	}
	if v.wrapPending || v.curCol+width > v.w { // 自动换行:末列挂起或宽字符放不下
		v.wrapPending = false
		v.curCol = 0
		v.lineFeed()
	}
	v.cells[v.curRow][v.curCol] = cluster
	for i := 1; i < width && v.curCol+i < v.w; i++ {
		v.cells[v.curRow][v.curCol+i] = ""
	}
	v.curCol += width
	if v.curCol >= v.w {
		v.curCol = v.w - 1
		v.wrapPending = true
	}
}

func (v *vtScreen) feed(s string) {
	// 先按 grapheme 切(宽字符、组合字整体落格),控制字符再拆成单字节:
	// uniseg 把 CRLF 当一个 cluster,终端却是两个动作。
	tokens := make([]string, 0, len(s))
	for g := uniseg.NewGraphemes(s); g.Next(); {
		c := g.Str()
		if strings.IndexFunc(c, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			for _, r := range c {
				tokens = append(tokens, string(r))
			}
			continue
		}
		tokens = append(tokens, c)
	}
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if tok != "\x1b" {
			switch tok {
			case "\r":
				v.curCol, v.wrapPending = 0, false
			case "\n", "\x0b", "\x0c":
				v.curCol = 0
				v.lineFeed()
			case "\a":
			default:
				v.put(tok)
			}
			continue
		}
		if i+1 >= len(tokens) {
			return
		}
		switch tokens[i+1] {
		case "[":
			j := i + 2
			for j < len(tokens) && (len(tokens[j]) != 1 || tokens[j][0] < 0x40 || tokens[j][0] > 0x7e) {
				j++
			}
			if j >= len(tokens) {
				return
			}
			v.csi(strings.Join(tokens[i+2:j], ""), tokens[j])
			i = j
		case "]": // OSC:到 BEL 或 ST(ESC \)为止,整段忽略
			j := i + 2
			for j < len(tokens) && tokens[j] != "\a" && tokens[j] != "\x1b" {
				j++
			}
			if j < len(tokens) && tokens[j] == "\x1b" {
				j++
			}
			i = j
		case "7":
			v.savedRow, v.savedCol = v.curRow, v.curCol
			i++
		case "8":
			if v.savedCol >= 0 {
				v.curRow, v.curCol = v.savedRow, v.savedCol
			}
			i++
		default:
			i++
		}
	}
}

func (v *vtScreen) csi(params string, final string) {
	private := strings.HasPrefix(params, "?")
	if private {
		return // 私有模式(1049/2026/25…):测试里不需要
	}
	var p []int
	for _, f := range strings.Split(params, ";") {
		n, err := strconv.Atoi(f)
		if err != nil {
			n = 0
		}
		p = append(p, n)
	}
	at := func(i, def int) int {
		if i < len(p) && p[i] > 0 {
			return p[i]
		}
		return def
	}
	clamp := func(n, lo, hi int) int {
		if n < lo {
			return lo
		}
		if n > hi {
			return hi
		}
		return n
	}
	switch final {
	case "H", "f":
		v.curRow = clamp(at(0, 1)-1, 0, v.h-1)
		v.curCol = clamp(at(1, 1)-1, 0, v.w-1)
		v.wrapPending = false
	case "A":
		v.curRow = clamp(v.curRow-at(0, 1), 0, v.h-1)
		v.wrapPending = false
	case "B":
		v.curRow = clamp(v.curRow+at(0, 1), 0, v.h-1)
		v.wrapPending = false
	case "C":
		v.curCol = clamp(v.curCol+at(0, 1), 0, v.w-1)
		v.wrapPending = false
	case "D":
		v.curCol = clamp(v.curCol-at(0, 1), 0, v.w-1)
		v.wrapPending = false
	case "G":
		v.curCol = clamp(at(0, 1)-1, 0, v.w-1)
		v.wrapPending = false
	case "K":
		switch at(0, 0) {
		case 0:
			for c := v.curCol; c < v.w; c++ {
				v.cells[v.curRow][c] = " "
			}
		case 1:
			for c := 0; c <= v.curCol && c < v.w; c++ {
				v.cells[v.curRow][c] = " "
			}
		case 2:
			v.clearRow(v.curRow)
		}
	case "J":
		if at(0, 0) >= 2 {
			for r := range v.cells {
				v.clearRow(r)
			}
		}
	case "r":
		v.top = clamp(at(0, 1)-1, 0, v.h-1)
		v.bottom = clamp(at(1, v.h)-1, v.top, v.h-1)
		v.curRow, v.curCol = 0, 0
	}
}
