// busy.go — 提交后到首段内容到来前的即时反馈:原地转圈"思考中…"。
// GLM 常常先沉默几秒才出第一个 token;没有这行,用户以为卡死。
// 任何真实输出(thinking / 正文 / 工具行)一到就清行让位。
package main

import (
	"fmt"
	"io"
	"sync"
	"time"
)

type busySpinner struct {
	w    io.Writer
	tty  bool
	mu   sync.Mutex
	on   bool
	stop chan struct{}
	done chan struct{}
}

func newBusySpinner(w io.Writer, tty bool) *busySpinner { return &busySpinner{w: w, tty: tty} }

// Start 开转;非 TTY 与重复调用都是 no-op。
func (b *busySpinner) Start() {
	if !b.tty {
		return
	}
	b.mu.Lock()
	if b.on {
		b.mu.Unlock()
		return
	}
	b.on = true
	b.stop, b.done = make(chan struct{}), make(chan struct{})
	b.mu.Unlock()

	go func() {
		defer close(b.done)
		frames := []string{"◐", "◓", "◑", "◒"}
		tk := time.NewTicker(180 * time.Millisecond)
		defer tk.Stop()
		i := 0
		for {
			select {
			case <-b.stop:
				fmt.Fprint(b.w, "\r\x1b[2K")
				return
			case <-tk.C:
				fmt.Fprintf(b.w, "\r\x1b[2K%s 思考中…", frames[i%len(frames)])
				i++
			}
		}
	}()
}

// Stop 清行并等转圈 goroutine 收口;没有在转就是 no-op。
func (b *busySpinner) Stop() {
	b.mu.Lock()
	if !b.on {
		b.mu.Unlock()
		return
	}
	b.on = false
	close(b.stop)
	b.mu.Unlock()
	<-b.done
}
