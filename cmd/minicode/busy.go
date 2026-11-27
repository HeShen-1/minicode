// busy.go — 提交后到首段内容到来前的即时反馈:原地转圈"思考中…"。
// GLM 常常先沉默几秒才出第一个 token;没有这行,用户以为卡死。
// 任何真实输出(thinking / 正文 / 工具行)一到就清行让位。
//
// #65 补两处空档假空闲:工具批次收口后模型还在想,转轮静默片刻再起回来
// (Schedule);line-mode 下正文按段落整段落屏,首段没到齐之前转轮改文案
// 「生成中…」继续转,而不是一收到第一个字就清掉(Generating)。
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
	label    string      // line-mode 转轮文案(思考中 / 生成中)
	hold     func() bool // #65:line-mode 让位条件(用户在光标行预打字):真时不画,免得盖掉回显
	sched    *time.Timer // #65:静默后起转的定时器;nil = 没排
	epoch    int         // Stop 递增;过期的定时器回调据此作废
}

// busyResumeDelay 工具批次收口后多久没动静才把转轮起回来:同一批次里相邻
// 两次工具调用只隔几毫秒,立刻起转会闪一下又被下一条工具行收掉。
const busyResumeDelay = 300 * time.Millisecond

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
	defer b.mu.Unlock()
	b.startLocked()
}

// startLocked 持锁开转(Stop 取消排程后不留竞态窗口)。调用方持锁。
func (b *busySpinner) startLocked() {
	if b.on {
		return
	}
	b.on = true
	b.label = "思考中…"
	if b.altTrans != nil { // alt:一块「思考中」,不动画、不 \r 清行
		b.altBlock = b.altTrans.addLine("✦ 思考中…", 0)
		return
	}
	b.stop, b.done = make(chan struct{}), make(chan struct{})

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
				b.mu.Lock()
				label, hold := b.label, b.hold
				b.mu.Unlock() // hold 会去读输入缓冲(另一把锁),不持 b.mu 调用
				if hold != nil && hold() {
					continue // 光标行上是用户预打的字:这一帧不画
				}
				fmt.Fprintf(b.w, "\r\x1b[2K%s %s", frames[i%len(frames)], label)
				i++
			}
		}
	}()
}

// Schedule #65:静默 delay 之后再把转轮起回来。工具批次收口后模型还在想,
// 这段时间界面不该像空闲;期间任何真实输出都经 Stop 取消排程。
func (b *busySpinner) Schedule(delay time.Duration) {
	if b == nil || !b.tty {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.on || b.sched != nil {
		return
	}
	epoch := b.epoch
	b.sched = time.AfterFunc(delay, func() { b.fire(epoch) })
}

// fire 排程到点:期间没被 Stop 作废才起转。
func (b *busySpinner) fire(epoch int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sched = nil
	if epoch != b.epoch {
		return
	}
	b.startLocked()
}

// Generating #65:声明模型正在产出正文。line-mode 的段落要整段到齐才落屏,
// 首段没到齐之前转轮改文案「生成中…」继续转(不在场就转起来),不留下
// 「收到字了却像空闲」的空档。alt-screen 的正文自己边到边画,无需转轮:no-op。
func (b *busySpinner) Generating() {
	if b == nil || !b.tty || b.altTrans != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.startLocked() // 开转会复位文案,「生成中…」要落在它之后
	b.label = "生成中…"
}

// Stop 清行并等转圈 goroutine 收口;没有在转就是 no-op。
// 同时作废排程中的 Schedule(#65):真实输出到了,就不必再起转。
func (b *busySpinner) Stop() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.epoch++
	if b.sched != nil {
		b.sched.Stop()
		b.sched = nil
	}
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
