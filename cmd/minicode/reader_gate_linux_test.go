//go:build linux

package main

import (
	"os"
	"testing"
	"time"
)

// 让位闸(评审 P1):挂起期间 tty 字节不被读走(留给 $EDITOR),
// resume 后读循环继续且不丢让位期间落进内核队列的字节。
// 无需时序 sleep:stop 状态在 read 循环里每圈复核,挂起先于读到达即安全。
func TestReaderGateSuspend(t *testing.T) {
	g := newReaderGate()
	if g == nil {
		t.Skip("os.Pipe 失败,无闸环境")
	}
	ttyR, ttyW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ttyR.Close()
	defer ttyW.Close()

	done := make(chan int, 1)
	go func() {
		buf := make([]byte, 16)
		n, _ := g.read(ttyR, buf)
		done <- n
	}()

	g.suspend()
	if _, err := ttyW.Write([]byte("ed")); err != nil { // 编辑器期间的键
		t.Fatal(err)
	}
	select {
	case n := <-done:
		t.Fatalf("挂起期间不该读走编辑器的键, got n=%d", n)
	case <-time.After(150 * time.Millisecond):
	}
	g.resume()
	select {
	case n := <-done:
		if n != 2 {
			t.Fatalf("resume 后应收到让位期间排队的 2 字节, got %d", n)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("resume 后读循环应恢复并读到队列字节")
	}
}
