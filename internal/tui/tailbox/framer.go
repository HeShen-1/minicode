package tailbox

import (
	"unicode"
	"unicode/utf8"
)

type escapeState uint8

const (
	ground escapeState = iota
	escape
	escapeIntermediate
	csi
	osc
	controlString
)

type framer struct {
	line       lineSlot
	utf8       [utf8.UTFMax]byte
	utf8Len    int
	badUTF8Rem uint8
	state      escapeState
	stringESC  bool
	pendingCR  bool
}

func (f *framer) writeByte(b *Buffer, c byte) {
	for {
		if f.badUTF8Rem > 0 {
			if c&0xc0 == 0x80 {
				f.consume(b, utf8.RuneError)
				f.badUTF8Rem--
				return
			}
			f.badUTF8Rem = 0
		}
		// 独立 C1 字节与 UTF-8 编码的 C1 都可能出现在子进程流中。
		if f.utf8Len == 0 && c < 0xa0 {
			f.consume(b, rune(c))
			return
		}
		f.utf8[f.utf8Len] = c
		p := f.utf8[:f.utf8Len+1]
		if !utf8.FullRune(p) {
			f.utf8Len++
			return
		}
		r, size := utf8.DecodeRune(p)
		if size == 1 && f.utf8Len != 0 {
			// #102:只消耗坏序列名义跨度内的续字节,让紧随的独立 C1 仍可识别。
			remaining := utf8ContCount(f.utf8[0]) - (f.utf8Len - 1)
			f.endUTF8(b)
			f.badUTF8Rem = uint8(max(0, remaining))
			continue
		}
		if size == 1 {
			f.badUTF8Rem = uint8(utf8ContCount(c))
		}
		f.utf8Len = 0
		f.consume(b, r)
		return
	}
}

// utf8ContCount 按首字节的名义跨度计数,包括解码器立即拒绝的首字节(#102)。
func utf8ContCount(starter byte) int {
	switch {
	case starter >= 0xc0 && starter <= 0xdf:
		return 1
	case starter >= 0xe0 && starter <= 0xef:
		return 2
	case starter >= 0xf0 && starter <= 0xf7:
		return 3
	default:
		return 0
	}
}

func (f *framer) endUTF8(b *Buffer) {
	for range f.utf8Len {
		f.consume(b, utf8.RuneError)
	}
	f.utf8Len = 0
	f.badUTF8Rem = 0
}

func (f *framer) consume(b *Buffer, r rune) {
	// OSC 接受 BEL 或 ST,其余控制字符串只接受 ST。跨 Write 保存 ESC。
	if f.state == osc || f.state == controlString {
		if r == 0x9c || (f.stringESC && r == '\\') || (f.state == osc && r == '\a') || r == 0x18 || r == 0x1a {
			f.state = ground
		}
		f.stringESC = f.state != ground && r == '\x1b'
		return
	}
	switch r {
	case '\x1b':
		f.state = escape
		return
	case 0x9b:
		f.state = csi
		return
	case 0x9d:
		f.state = osc
		return
	case 0x90, 0x98, 0x9e, 0x9f:
		f.state = controlString
		return
	case 0x18, 0x1a:
		f.state = ground
		return
	}
	if f.state != ground && r >= 0x20 {
		f.consumeEscape(r)
		return
	}
	switch r {
	case '\n':
		b.commit(f)
	case '\r':
		// 对 CRLF 保留原行;裸 CR 等可见字节到来才原地重写进度。
		f.pendingCR = true
	case '\t':
		f.appendText(b, []byte("    "))
	case '\u2028', '\u2029':
		// #102:tmux 把这两个分隔符画成一列,归一成空格以保留防折行余量。
		f.appendText(b, []byte(" "))
	default:
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || (r >= 0xa0 && r != '\u200d' && unicode.Is(unicode.Cf, r)) {
			return
		}
		var encoded [utf8.UTFMax]byte
		n := utf8.EncodeRune(encoded[:], r)
		f.appendText(b, encoded[:n])
	}
}

func (f *framer) consumeEscape(r rune) {
	if f.state == escape {
		switch r {
		case '[':
			f.state = csi
			return
		case ']':
			f.state = osc
			return
		case 'P', 'X', '^', '_':
			f.state = controlString
			return
		}
	}
	if f.state == csi {
		if r >= 0x40 && r <= 0x7e {
			f.state = ground
		}
		return
	}
	switch {
	case r >= 0x20 && r <= 0x2f:
		f.state = escapeIntermediate
	case r >= 0x30 && r <= 0x7e:
		f.state = ground
	}
}

func (f *framer) resetLine() {
	f.line.length, f.line.truncated, f.line.order = 0, false, 0
	f.pendingCR = false
}

func (f *framer) appendText(b *Buffer, encoded []byte) {
	if f.pendingCR {
		f.resetLine()
	}
	if f.line.truncated {
		return // #102:仍扫描终端状态与 CR/LF,无需重扫已保留的前缀。
	}
	if f.line.length+len(encoded) > len(f.line.data) {
		f.line.truncated = true
	} else {
		f.line.length += copy(f.line.data[f.line.length:], encoded)
	}
	b.order++
	f.line.order = b.order
}
