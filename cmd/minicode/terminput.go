// 终端输入解析(#24):把 cbreak 模式下的字节流还原成「行 / Shift+Tab / 粘贴」。
// 手写轻量 ANSI 处理,不引 TUI 框架:REPL 的信号/行源/confirm 结构不动。
//
// 认识的序列只有三样,其余(方向键等)整段吞掉不进缓冲:
//   - Shift+Tab:  ESC [ Z
//   - 粘贴开始:   ESC [ 200 ~  …  粘贴结束: ESC [ 201 ~
//     包裹内容整块进编辑缓冲,内部换行不是 Enter——多行粘贴不被逐行执行;
//   - Enter:      \r 或 \n(\r 后紧跟的 \n 吞掉,防把 Enter 发成 \r\n 的终端双提交)。
//
// 另外处理基本的行编辑:退格(\x7f/\x08,按显示宽度抹除)与 Ctrl-D
// (空行 = EOF,非空 = 删字)。本类型是纯状态机:feed 进字节,出事件,
// 回显由事件携带、调用方决定往哪写——测试不需要真终端。
package main

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// evKind 输入事件的种类。
type evKind int

const (
	evEcho     evKind = iota // Text:已进缓冲的可见文本(含粘贴块),调用方负责回显
	evErase                  // Text:退格的回显抹除序列(按被删 rune 的显示宽度构造)
	evLine                   // Text:提交的一行(含粘贴进来的内嵌换行)
	evShiftTab               // Shift+Tab:权限档位循环(#24)
	evTab                    // Tab:斜杠命令补全(#31 实机反馈);绝不进缓冲
	evEOF                    // 空行上的 Ctrl-D:输入流结束(同非 TTY 路径的 EOF)
	evUp                     // ↑:菜单导航/草稿历史(#33)
	evDown                   // ↓:同上
	evLeft                   // ←:查看器切页(#33)
	evRight                  // →:同上
	evPageUp                 // PageUp:对话回看(alt-screen 固定布局)
	evPageDown               // PageDown:回到实时
	evEsc                    // 孤立 Esc(30ms 判定):收起菜单;波2兼打断
)

// inputEvent 是解析器的一个输出事件。Kind 判别,Text 只在 echo/erase/line 有值。
type inputEvent struct {
	Kind evKind
	Text string
}

// pasteStart/pasteEnd 是 bracketed paste 的起止标记(xterm 约定)。
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// maxPasteRunes 单次粘贴的字数上限:终端漏发结束标记时兜底,
// 不让一次故障把之后所有输入都吞进粘贴。
const maxPasteRunes = 100_000

// maxEscLen 单个转义序列的最长字节数:垃圾字节流不会把解析器挂在 esc 态。
const maxEscLen = 32

// inputParser 是行装配状态机:编辑缓冲 + 粘贴态 + 未处理字节尾。
// feed 可任意分块,半个转义序列 / 半个多字节 rune 留在 pend 等下一块。
type inputParser struct {
	runes   []rune // 当前编辑缓冲(用户敲的可见字符 + 粘贴内容)
	inPaste bool   // 收到 \x1b[200~ 后为真:换行不再是 Enter
	pend    []byte // 尚未消费的字节(可能半个序列/半个 rune)
	skipNL  bool   // 刚以 \r 提交:紧随的 \n 吞掉
}

// newInputParser 造一个空解析器。
func newInputParser() *inputParser { return &inputParser{} }

// feed 处理一块终端字节,返回按序产生的事件。
func (p *inputParser) feed(data []byte) []inputEvent {
	p.pend = append(p.pend, data...)
	var evs []inputEvent
	for len(p.pend) > 0 {
		n, ev := p.step()
		if n == 0 {
			break // 半截序列/半截 rune:等下一块
		}
		if ev != nil {
			evs = append(evs, *ev)
		}
		p.pend = p.pend[n:]
	}
	return evs
}

// step 消费 pend 开头的一个「单元」:一个控制键、一个完整转义序列、一个 rune
// 或粘贴内容的一整段。返回消耗字节数(0 = 数据不足,等下一块)与事件(可为 nil)。
func (p *inputParser) step() (int, *inputEvent) {
	if p.inPaste {
		return p.stepPaste()
	}
	b := p.pend[0]
	if p.skipNL && b == '\n' { // \r 后紧跟的 \n:同一次 Enter,吞掉
		p.skipNL = false
		return 1, nil
	}
	p.skipNL = false // 任何其他字节都打断 \r\n 配对
	switch {
	case b == 0x1b:
		return p.stepEscape()
	case b == '\r': // Enter:提交一行
		text := string(p.runes)
		p.runes = p.runes[:0]
		p.skipNL = true
		return 1, &inputEvent{Kind: evLine, Text: text}
	case b == '\n': // 独立的 \n 也是 Enter
		text := string(p.runes)
		p.runes = p.runes[:0]
		return 1, &inputEvent{Kind: evLine, Text: text}
	case b == 0x7f || b == 0x08: // 退格
		return 1, p.erase()
	case b == 0x04: // Ctrl-D:空行 = EOF,非空 = 删字(readline 语义)
		if len(p.runes) == 0 {
			return 1, &inputEvent{Kind: evEOF}
		}
		return 1, p.erase()
	case b == 0x03: // Ctrl-D 语义兜底:ISIG 开着时 Ctrl-C 走信号,到不了这里
		p.runes = p.runes[:0]
		return 1, &inputEvent{Kind: evEOF}
	case b == '\t': // Tab:补全事件,不进缓冲(制表符混进缓冲会炸框排版)
		return 1, &inputEvent{Kind: evTab}
	case b < 0x20 && b != '\t': // 其余控制字符:忽略
		return 1, nil
	default: // 可见字节:按 rune 解码(跨块半截留到下次)
		r, size := utf8.DecodeRune(p.pend)
		if r == utf8.RuneError && size == 1 {
			if runePrefixIncomplete(p.pend) {
				return 0, nil // 合法首字节、后半截还没到:等下一块
			}
			// 非法字节(0xC0/0xC1/0xF5-0xFF 或续字节已坏):丢一个字节重同步。
			// 单个坏字节绝不永久挂起解析器(Review #4)。
			return 1, nil
		}
		p.runes = append(p.runes, r)
		return size, &inputEvent{Kind: evEcho, Text: string(r)}
	}
}

// utf8SeqLen 报告以 b 为首字节的 UTF-8 序列总长;非合法首字节返回 -1
// (0x80-0xBF 续字节、0xC0/0xC1 过长编码、0xF5-0xFF 超出 Unicode 范围)。
func utf8SeqLen(b byte) int {
	switch {
	case b < 0x80:
		return 1
	case b < 0xC2:
		return -1
	case b < 0xE0:
		return 2
	case b < 0xF0:
		return 3
	case b < 0xF5:
		return 4
	default:
		return -1
	}
}

// runePrefixIncomplete 报告 pend 开头是否「合法 rune 的未完前缀」:
// 首字节是合法 lead、序列还没攒够、且已到达的后续字节都还是合法续字节。
// 三者齐备才值得跨块等待;否则等待没有意义,调用方直接重同步——
// 这保证等待是有界的,坏字节流不会把解析器挂死。
func runePrefixIncomplete(pend []byte) bool {
	n := utf8SeqLen(pend[0])
	if n <= 1 || len(pend) >= n {
		return false // 非 lead / 可判定 / 已可证非法
	}
	for _, c := range pend[1:] {
		if c < 0x80 || c > 0xBF {
			return false // 续字节位置已非法:不用等后续了
		}
	}
	return true
}

// stepPaste 处理粘贴态:找到完整结束标记则整块收编并退出粘贴;没找到则
// 收编安全部分(留住可能是半截结束标记的尾巴)。返回值语义同 step。
func (p *inputParser) stepPaste() (int, *inputEvent) {
	if i := bytes.Index(p.pend, []byte(pasteEnd)); i >= 0 {
		p.inPaste = false
		return i + len(pasteEnd), p.addPaste(p.pend[:i])
	}
	// 没有完整标记:末尾可能是半截标记,扣住等下一块
	hold := 0
	for l := min(len(p.pend), len(pasteEnd)); l > 0; l-- {
		if bytes.HasSuffix(p.pend, []byte(pasteEnd[:l])) {
			hold = l
			break
		}
	}
	content := p.pend[:len(p.pend)-hold]
	if len(p.runes) > maxPasteRunes { // 结束标记丢了:强收,别吞掉后续输入
		p.inPaste = false
	}
	return len(content), p.addPaste(content)
}

// addPaste 把一段粘贴内容归一换行(\r\n、\r → \n)后整块进缓冲,回显一次。
func (p *inputParser) addPaste(content []byte) *inputEvent {
	s := bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
	s = bytes.ReplaceAll(s, []byte("\r"), []byte("\n"))
	if len(s) == 0 {
		return nil
	}
	text := string(s)
	p.runes = append(p.runes, []rune(text)...)
	return &inputEvent{Kind: evEcho, Text: text}
}

// stepEscape 解析 ESC 开头的序列:认识 Shift+Tab 与粘贴起止,其余整段吞掉。
func (p *inputParser) stepEscape() (int, *inputEvent) {
	if len(p.pend) < 2 {
		return 0, nil // 只有 ESC:等下一个字节
	}
	switch p.pend[1] {
	case '[': // CSI:攒到终止字节(@~)
		for i := 2; i < len(p.pend); i++ {
			if p.pend[i] < 0x40 || p.pend[i] > 0x7e {
				continue // 参数字节,继续攒
			}
			params := string(p.pend[2:i]) // 终止字节前的参数段
			final := p.pend[i]
			switch {
			case final == 'Z': // ESC [ Z = Shift+Tab(#24)
				return i + 1, &inputEvent{Kind: evShiftTab}
			case final == 'A' && params == "": // ESC [ A = ↑
				return i + 1, &inputEvent{Kind: evUp}
			case final == 'B' && params == "": // ESC [ B = ↓
				return i + 1, &inputEvent{Kind: evDown}
			case final == 'C' && params == "": // ESC [ C = →(#33 查看器切页)
				return i + 1, &inputEvent{Kind: evRight}
			case final == 'D' && params == "": // ESC [ D = ←
				return i + 1, &inputEvent{Kind: evLeft}
			case final == '~' && params == "5": // ESC [ 5 ~ = PageUp(对话回看)
				return i + 1, &inputEvent{Kind: evPageUp}
			case final == '~' && params == "6": // ESC [ 6 ~ = PageDown(回到实时)
				return i + 1, &inputEvent{Kind: evPageDown}
			case final == '~' && params == "200": // ESC [ 200 ~ = 粘贴开始
				return i + 1, p.startPaste()
			default: // 方向键、stray "201~" 等:吞掉
				return i + 1, nil
			}
		}
		if len(p.pend) > maxEscLen { // 垃圾流太长:整段放弃
			return len(p.pend), nil
		}
		return 0, nil // 序列没完:等下一块
	case 'O': // SS3: \x1bOA/B = ↑↓, other 3-byte seqs swallowed
		if len(p.pend) < 3 {
			return 0, nil
		}
		switch p.pend[2] {
		case 'A':
			return 3, &inputEvent{Kind: evUp}
		case 'B':
			return 3, &inputEvent{Kind: evDown}
		case 'C':
			return 3, &inputEvent{Kind: evRight}
		case 'D':
			return 3, &inputEvent{Kind: evLeft}
		}
		return 3, nil
	default: // ESC + 单字节(Alt 键一类):吞掉
		return 2, nil
	}
}

// startPaste 进入粘贴态;标记后面的内容走 stepPaste。
func (p *inputParser) startPaste() *inputEvent {
	p.inPaste = true
	return nil
}

// erase 删缓冲末尾一个 rune,并按其显示宽度构造回显抹除序列
// (\b × w + 空格 × w + \b × w),中文双宽也抹干净。
func (p *inputParser) erase() *inputEvent {
	if len(p.runes) == 0 {
		return nil // 空缓冲退格:no-op
	}
	r := p.runes[len(p.runes)-1]
	p.runes = p.runes[:len(p.runes)-1]
	w := uniseg.StringWidth(string(r))
	if w < 1 {
		w = 1
	}
	bs := strings.Repeat("\b", w)
	return &inputEvent{Kind: evErase, Text: bs + strings.Repeat(" ", w) + bs}
}

// EscArmed 报告 pend 是否恰好攥着一个孤立 ESC:读循环据此做限期读判定。
func (p *inputParser) EscArmed() bool {
	return len(p.pend) == 1 && p.pend[0] == 0x1b
}

// TakeEsc 消费孤立 ESC(限期读超时后调用):出 evEsc 事件。
func (p *inputParser) TakeEsc() *inputEvent {
	if !p.EscArmed() {
		return nil
	}
	p.pend = p.pend[:0]
	return &inputEvent{Kind: evEsc}
}
