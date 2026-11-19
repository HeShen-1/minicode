// transcript.go — 固定布局下跟踪"下一段输出该落在哪一行"。
// ANSI 滚动区自己会处理溢出滚动,我们只需在内容少时不要把输出推到区底:
// 所有 TTY 输出经 trans.writer() 写出,按 \n 计数推进 row;越界后夹在区底,
// 之后交给终端滚动。
package main

import (
	"bytes"
	"io"
)

type transcript struct {
	out         io.Writer
	top, bottom int
	row         int // 下一段输出的绝对行号(1 基)
}

func newTranscript(out io.Writer, top, bottom int) *transcript {
	return &transcript{out: out, top: top, bottom: bottom, row: top}
}

// writer 包一层:记录写入的换行数,推进当前行。
func (t *transcript) writer() io.Writer { return transWriter{t} }

type transWriter struct{ t *transcript }

func (w transWriter) Write(p []byte) (int, error) {
	n := bytes.Count(p, []byte("\n"))
	written, err := w.t.out.Write(p)
	w.t.advance(n)
	return written, err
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
func (t *transcript) reset() { t.row = t.top }
