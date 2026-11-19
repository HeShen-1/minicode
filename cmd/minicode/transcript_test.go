package main

import (
	"bytes"
	"fmt"
	"testing"
)

func TestTranscriptAdvanceAndClamp(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 10)
	if got := tr.seek(); got != at(2, 1) {
		t.Fatalf("初始应从 header 下方起, got %q", got)
	}
	fmt.Fprint(tr.writer(), "first\nsecond\n") // 两行,光标停在第二行
	if tr.row != 4 {
		t.Fatalf("推进两行应到 4, got %d", tr.row)
	}
	fmt.Fprint(tr.writer(), "wrap\n") // 再多一行,应到 5
	if tr.row != 5 {
		t.Fatalf("got %d", tr.row)
	}
	for i := 0; i < 20; i++ {
		fmt.Fprintln(tr.writer(), "overflow")
	}
	if tr.row != 10 { // 夹在区底,之后交给终端滚动
		t.Fatalf("应夹在区底 10, got %d", tr.row)
	}
	if buf.Len() == 0 {
		t.Fatal("写入应透传到下游")
	}
}

func TestTranscriptReset(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 10)
	tr.advance(7)
	tr.reset()
	if tr.row != 2 {
		t.Fatalf("reset 应回区顶, got %d", tr.row)
	}
}
