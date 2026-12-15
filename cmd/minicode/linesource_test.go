package main

import (
	"io"
	"os"
	"reflect"
	"testing"
	"time"
)

// 非 TTY(os.Pipe 不给 termios):退回逐行 Scanner,行为与 #24 之前一致,
// EOF 关行通道——评测与管道输入零 TTY 假设。
func TestLineSourceScannerPath(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { inR.Close(); outR.Close() }()

	src := newLineSource(inR, outW, true)
	if src.restore != nil {
		t.Fatal("非 TTY 不得进入 cbreak 模式")
	}
	go src.run()
	if _, err := inW.WriteString("a\nb\n"); err != nil {
		t.Fatal(err)
	}
	inW.Close() // EOF

	var got []string
	for l := range src.Lines() {
		got = append(got, l)
	}
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("非 TTY 行源应逐行透传, got %v", got)
	}
}

// dispatch 事件接线:echo/erase 写回显流,ShiftTab 进换档键通道,
// line 进行通道,EOF 报告输入流结束。回调全异步,主循环 select 形状不变。
func TestLineSourceDispatch(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { inR.Close(); inW.Close(); outR.Close(); outW.Close() }()

	src := newLineSource(inR, outW, true)
	lineCh := make(chan string, 1)
	modeCh := make(chan struct{}, 1)
	go func() { lineCh <- (<-src.Lines()) }()
	go func() { <-src.ModeKeys(); modeCh <- struct{}{} }()

	done := src.dispatch([]inputEvent{
		{Kind: evEcho, Text: "你好"},
		{Kind: evErase, Text: "\b\b  \b\b"},
		{Kind: evShiftTab},
		{Kind: evLine, Text: "hi"},
	})
	if done {
		t.Fatal("无 EOF 不该结束")
	}

	buf := make([]byte, len("你好")+len("\b\b  \b\b"))
	if _, err := io.ReadFull(outR, buf); err != nil {
		t.Fatalf("回显读取: %v", err)
	}
	if string(buf) != "你好\b\b  \b\b" {
		t.Fatalf("echo/erase 应写回显流, got %q", string(buf))
	}
	select {
	case l := <-lineCh:
		if l != "hi" {
			t.Fatalf("line 事件应进行通道, got %q", l)
		}
	case <-time.After(time.Second):
		t.Fatal("line 事件未送达")
	}
	select {
	case <-modeCh:
	case <-time.After(time.Second):
		t.Fatal("ShiftTab 未送达换档键通道")
	}

	if !src.dispatch([]inputEvent{{Kind: evEOF}}) {
		t.Fatal("EOF 应报告输入流结束")
	}
}

// Shift+Tab 忙时合并不阻塞:换档键通道容量 1,连打只留最新信号,解析不停摆。
func TestLineSourceModeKeyCoalesce(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { inR.Close(); inW.Close(); outR.Close(); outW.Close() }()

	src := newLineSource(inR, outW, true)
	for i := 0; i < 10; i++ {
		src.dispatch([]inputEvent{{Kind: evShiftTab}})
	}
	select {
	case <-src.ModeKeys():
	default:
		t.Fatal("换档键通道应留存一个信号")
	}
}

// Current 暴露编辑缓冲:Shift+Tab 重绘提示行时不丢用户已敲的字(含粘贴的多行)。
func TestLineSourceCurrentBuffer(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { inR.Close(); inW.Close(); outR.Close(); outW.Close() }()

	src := newLineSource(inR, outW, true)
	if src.Current() != "" {
		t.Fatalf("初始缓冲应为空, got %q", src.Current())
	}
	src.mu.Lock()
	src.parser.feed([]byte("ab你\x1b[200~x\ny\x1b[201~"))
	src.mu.Unlock()
	if cur := src.Current(); cur != "ab你x\ny" {
		t.Fatalf("Current 应含已敲字符与粘贴内容, got %q", cur)
	}
}
