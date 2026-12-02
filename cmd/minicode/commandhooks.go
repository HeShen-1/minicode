// commandhooks.go — run_command 流式显示的显示层适配(#48)。
//
// tools.CommandHooks 的回调从 agent goroutine / os/exec 拷贝 goroutine 打进来。
// 每个调用在 Started 时把 jobID 绑到 toolView 当前块的块 ID;之后 Chunk /
// Finished 一律按块 ID 定点更新——后台任务完成时 tv.cur 早已换人,不能靠
// 「当前工具」定位。节流 ≥80ms 在这里做,避免逐行重画闪屏。
package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// streamThrottle 两次原地重画的最小间隔(#48):行到即攒,80ms 合并一次。
const streamThrottle = 80 * time.Millisecond

type commandHooks struct {
	tv       *toolView
	nt       *notifier
	mu       sync.Mutex
	binds    map[int]*commandBind
	bgNotify *bgNotifier // #65:后台任务完成注入;nil = 关闭(非 TTY / 配置 off)
}

type commandBind struct {
	releaseAfterFlush bool // 子代理的最后一条旧式预览仍属于运行中的 task 卡。

	tail    *commandTail
	card    *liveTool // 移交后供晚退出回填，由 tv.mu 保护，废弃记录本时断开。
	block   blockID
	name    string
	input   map[string]any
	pending string      // 待刷新的预览(最近一行)
	timer   *time.Timer // 非 nil = 节流窗口在等
	bgID    int         // 0 = 前台;非 0 = 已转后台
	started time.Time
}

func newCommandHooks(tv *toolView, nt *notifier) *commandHooks {
	return &commandHooks{tv: tv, nt: nt, binds: make(map[int]*commandBind)}
}

// Started 必须在 cmd.Start 前被调用(tools.CommandRunner 保证),此时 tv.cur
// 正是刚落运行行的那次工具调用。
func (h *commandHooks) Started(jobID int, command string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tv.mu.Lock()
	defer h.tv.mu.Unlock()
	if cur := h.tv.active; cur != nil && cur.Duration == 0 {
		b := &commandBind{started: time.Now()}
		if h.tv.admitsTailLocked(cur, command) {
			b.tail = newCommandTail()
			b.tail.generation = h.tv.generation
			cur.tail = b.tail // 启动前即可收到字节，也必须能随本代一起释放。
		} else {
			b.block, b.name, b.input = cur.id, cur.Name, cur.Input
		}
		h.binds[jobID] = b
	}
}

func (h *commandHooks) Chunk(jobID int, line string) {
	h.mu.Lock()
	b := h.binds[jobID]
	if b == nil || b.tail != nil {
		h.mu.Unlock()
		return
	}
	b.pending = displayChunk(line)
	if b.timer != nil { // 节流:已有定时器,本行并进 pending 一起画
		h.mu.Unlock()
		return
	}
	b.timer = time.AfterFunc(streamThrottle, func() { h.flush(jobID) })
	h.mu.Unlock()
}

// flush 把攒下的预览原地写进块。前台工具已被 Finish 收口(且未转后台)时
// 跳过,防止迟到的定时器把最终行覆盖回「运行中」。
func (h *commandHooks) flush(jobID int) {
	h.mu.Lock()
	b := h.binds[jobID]
	if b == nil {
		h.mu.Unlock()
		return
	}
	b.timer = nil
	if b.releaseAfterFlush {
		delete(h.binds, jobID)
	}
	pending, block, name, input, bg := b.pending, b.block, b.name, b.input, b.bgID
	h.mu.Unlock()
	if bg == 0 && !h.tv.isRunningBlock(block) {
		return
	}
	h.tv.StreamAt(block, name, input, pending)
}

// TimeoutSoon 超时前提示立即刷新,不进节流窗口(#48)。
func (h *commandHooks) TimeoutSoon(jobID int, remain time.Duration) {
	h.mu.Lock()
	b := h.binds[jobID]
	if b == nil {
		h.mu.Unlock()
		return
	}
	notice := fmt.Sprintf("⚠ %d 秒后转后台", int(remain.Seconds()))
	if b.tail != nil {
		h.tv.mu.Lock()
		if cur := h.tv.cur; cur != nil && cur.tail == b.tail && cur.Duration == 0 && cur.trans == h.tv.trans {
			cur.Preview = notice
			h.tv.paintTailLocked(cur)
		}
		h.tv.mu.Unlock()
		h.mu.Unlock()
		return
	}
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.pending = notice
	h.mu.Unlock()
	h.flush(jobID)
}

// Backgrounded 停掉节流并记下后台号;完成 BEL 在这里预装(#48)。
func (h *commandHooks) Backgrounded(jobID, bgID int) {
	h.mu.Lock()
	if b := h.binds[jobID]; b != nil {
		b.bgID = bgID
		if b.tail != nil {
			h.tv.transferTail(b, bgID)
		}
		if b.timer != nil {
			b.timer.Stop()
			b.timer = nil
		}
	}
	h.mu.Unlock()
	if h.nt != nil {
		h.nt.ClearBell(bellKey(bgID))
	}
}

// Finished 后台任务收口:块内落「后台 #N 完成 → exit M」+ BEL(#48);
// 同时通知注入器(#65):REPL 主循环据此开启新一轮模型调用。
func (h *commandHooks) Finished(jobID, bgID, exitCode int) {
	if h.bgNotify != nil {
		h.bgNotify.push(bgID)
	}
	h.mu.Lock()
	b := h.binds[jobID]
	if b == nil {
		h.mu.Unlock()
		return
	}
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	delete(h.binds, jobID)
	if b.tail != nil {
		h.tv.completeBackgroundTail(b, bgID, exitCode)
		h.mu.Unlock()
		if h.nt != nil {
			h.nt.Bell(bellKey(bgID))
		}
		return
	}
	block, name, input := b.block, b.name, b.input
	elapsed := time.Since(b.started)
	h.mu.Unlock()
	text := fmt.Sprintf("后台 #%d 完成 → exit %d", bgID, exitCode)
	h.tv.FinishBackground(block, name, input, text, exitCode, elapsed)
	if h.nt != nil {
		h.nt.Bell(bellKey(bgID))
	}
}

func bellKey(bgID int) string { return fmt.Sprintf("bg:%d", bgID) }

// displayChunk 流式预览只取单行、限长,避免一条输出把工具行撑爆(#48)。
func displayChunk(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 80 {
		s = s[:80] + "…"
	}
	return s
}
