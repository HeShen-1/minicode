package main

import (
	"time"

	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui/tailbox"
)

// 固定布局由 replScreen 发布;任务必须对应当前主工具的这一次调用(#103)。
func (tv *toolView) admitsTailLocked(cur *liveTool, command string) bool {
	frame := cardConfig().Theme.InputFrame
	return tv.commandTailLines > 0 && tv.enabledLocked() && (frame == "round" || frame == "double") &&
		cur.Name == "run_command" && cur.Input["command"] == command && cur.trans == tv.trans && tv.trans.has(cur.id)
}

func (h *commandHooks) BindCommandBytes(jobID int) func(tools.CommandStream, []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b := h.binds[jobID]
	if b == nil || b.tail == nil {
		return nil
	}
	tail := b.tail
	return func(stream tools.CommandStream, p []byte) {
		tail.mu.Lock()
		if tail.buffer != nil {
			tail.buffer.Write(tailbox.Stream(stream), p)
		}
		tail.mu.Unlock()
	}
}

func (h *commandHooks) ProcessStarted(jobID int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b := h.binds[jobID]
	if b == nil || b.tail == nil {
		return
	}
	h.tv.mu.Lock()
	defer h.tv.mu.Unlock()
	cur := h.tv.active
	if cur == nil || cur.tail != b.tail {
		return
	}
	cur.CommandTail = true
	b.started = time.Now()
	cur.RunningElapsed = time.Nanosecond
	b.timer = time.AfterFunc(streamThrottle, func() { h.tickTail(jobID) })
}

func (h *commandHooks) tickTail(jobID int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b := h.binds[jobID]
	if b == nil || b.bgID != 0 {
		return
	}
	h.tv.mu.Lock()
	defer h.tv.mu.Unlock()
	cur := h.tv.cur
	if cur == nil || cur.tail != b.tail || cur.Duration != 0 || !cur.trans.has(cur.id) {
		return
	}
	cur.RunningElapsed = time.Since(b.started)
	if h.tv.trans == cur.trans {
		h.tv.paintTailLocked(cur)
	}
	b.timer.Reset(streamThrottle)
}

func (h *commandHooks) ForegroundEnded(jobID int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if b := h.binds[jobID]; b != nil && b.timer != nil {
		if b.tail == nil {
			b.releaseAfterFlush = true
			return
		}
		b.timer.Stop()
	}
	delete(h.binds, jobID)
}
