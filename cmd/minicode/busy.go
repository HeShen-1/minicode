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
	w        io.Writer
	tty      bool
	altTrans *transcript // alt-screen:转轮作为一个块进 transcript,不 \r 原地清行(#38)
	altBlock blockID     // 当前转轮块 ID;-1 = 无
	mu       sync.Mutex
	on       bool
	stop     chan struct{}
	done     chan struct{}
}

func newBusySpinner(w io.Writer, tty bool) *busySpinner {
	return &busySpinner{w: w, tty: tty, altBlock: -1}
}

// newAltBusySpinner 在固定布局下用 transcript 块承载「思考中」:启停都走
// 同一把 trans 锁,完成收口按块删除并整区重画,不留残行(#38)。
func newAltBusySpinner(trans *transcript) *busySpinner {
	return &busySpinner{w: trans.writer(), tty: true, altTrans: trans, altBlock: -1}
}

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
	if b.altTrans != nil { // alt:一块「思考中」,不动画、不 \r 清行
		b.altBlock = b.altTrans.addLine("✦ 思考中…", 0)
		b.mu.Unlock()
		return
	}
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
	if b.altTrans != nil { // alt:按块删掉转轮,不留下残行(#38)
		id := b.altBlock
		b.altBlock = -1
		b.mu.Unlock()
		if id >= 0 {
			b.altTrans.removeBlocks([]blockID{id})
		}
		return
	}
	close(b.stop)
	b.mu.Unlock()
	<-b.done
}
