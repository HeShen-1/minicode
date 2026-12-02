package main

import (
	"fmt"
	"io"
)

// writer 包一层:记录写入的块,推进当前行。
func (t *transcript) writer() io.Writer { return transWriter{t} }

type transWriter struct{ t *transcript }

func (w transWriter) Write(p []byte) (int, error) {
	t := w.t
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writeLocked(p)
}

// completionLine 写同样的行模式字节,并在同一把锁内拿到实际标题块 ID(#98)。
func (w transWriter) completionLine(line string) (blockID, bool) {
	t := w.t
	t.mu.Lock()
	defer t.mu.Unlock()
	id := t.nextID
	if t.open && len(t.blocks) > 0 {
		id = t.blocks[len(t.blocks)-1].id
	}
	p := []byte(line + "\n")
	n, err := t.writeLocked(p)
	return id, err == nil && n == len(p)
}

func (t *transcript) writeLocked(p []byte) (int, error) {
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
