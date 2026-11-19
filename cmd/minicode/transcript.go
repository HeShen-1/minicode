// transcript.go — 固定布局下跟踪输出位置,并保留全部输出行供 PageUp/PageDown 回看。
// ANSI 滚动区自己处理溢出滚动,我们只在内容少时把下一段输出放在 header 下方;
// 所有 TTY 输出经 trans.writer() 写出,按 \n 推进 row 并存行,越界后夹在区底。
package main

import (
	"fmt"
	"io"
	"strings"
)

type transcript struct {
	out         io.Writer
	top, bottom int
	row         int      // 下一段输出的绝对行号(1 基)
	lines       []string // 全部输出行(含 SGR),供回看
	open        bool     // 末行尚未收到 \n(下一段要接在它后面)
	offset      int      // 0 = 实时(看最新);>0 = 向上回看的行数
}

func newTranscript(out io.Writer, top, bottom int) *transcript {
	return &transcript{out: out, top: top, bottom: bottom, row: top}
}

// writer 包一层:记录写入的行,推进当前行。
func (t *transcript) writer() io.Writer { return transWriter{t} }

type transWriter struct{ t *transcript }

func (w transWriter) Write(p []byte) (int, error) {
	written, err := w.t.out.Write(p)
	if written > 0 {
		w.t.record(string(p[:written]))
	}
	return written, err
}

// record 把一块输出拆行存起来,并按换行数推进 row。
func (t *transcript) record(s string) {
	endsNL := strings.HasSuffix(s, "\n")
	parts := strings.Split(s, "\n")
	if endsNL {
		parts = parts[:len(parts)-1] // 末尾 \n 的空段不是新行
	}
	for i, part := range parts {
		if i == 0 && t.open && len(t.lines) > 0 {
			t.lines[len(t.lines)-1] += part // 接到未换行的末行
		} else {
			t.lines = append(t.lines, part)
		}
	}
	t.open = !endsNL && len(s) > 0
	t.row = t.top + len(t.lines)
	if t.open {
		t.row-- // 光标还在未换行的末行上
	}
	if t.row > t.bottom {
		t.row = t.bottom
	}
}

// writeLines 把整行写进 transcript(横幅/回显用),等价于 Fprintln 到 writer。
func (t *transcript) writeLines(lines []string) {
	for _, l := range lines {
		fmt.Fprintln(t.writer(), l)
	}
}

func (t *transcript) advance(n int) {
	t.row += n
	if t.row > t.bottom {
		t.row = t.bottom
	}
}

// seek 把光标移到下一段输出的起点。
func (t *transcript) seek() string { return at(t.row, 1) }

// reset 重置到区顶(/new 清屏后)。
func (t *transcript) reset() {
	t.row, t.lines, t.open, t.offset = t.top, nil, false, 0
}

// visible 滚动区可见行数。
func (t *transcript) visible() int { return t.bottom - t.top + 1 }

// scrollBy 向上(delta<0)/向下(delta>0)翻页,夹在 [0, 可回看上限]。
func (t *transcript) scrollBy(delta int) {
	max := len(t.lines) - t.visible()
	if max < 0 {
		max = 0
	}
	t.offset += -delta * (t.visible() - 1) // 上翻一屏 = offset 增加
	if t.offset < 0 {
		t.offset = 0
	}
	if t.offset > max {
		t.offset = max
	}
}

// live 回到底部(一打字就调用)。
func (t *transcript) live() { t.offset = 0 }

// view 当前应显示在滚动区的行(不足补空)。
func (t *transcript) view(width int) []string {
	n := t.visible()
	end := len(t.lines) - t.offset
	if end > len(t.lines) {
		end = len(t.lines)
	}
	start := end - n
	if start < 0 {
		start = 0
		end = start + n
		if end > len(t.lines) {
			end = len(t.lines)
		}
	}
	rows := make([]string, 0, n)
	for i := start; i < end; i++ {
		rows = append(rows, fitHead(t.lines[i], width))
	}
	for len(rows) < n {
		rows = append(rows, "")
	}
	return rows
}
