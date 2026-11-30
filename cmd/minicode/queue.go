// queue.go — agent 忙时的消息队列(#44C)。纯状态机,可单测:无时钟、无 IO、
// 不落盘(崩溃即弃)。非 TTY 管道从不构造队列,逐行照读行为不变。
package main

import (
	"fmt"
	"strings"

	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/tui"
)

// messageQueue 是「忙时 Enter 入队、回合结束按序消费」的队列。
type messageQueue struct {
	items []string
	sel   int // 当前选中项(↑↓ 移动,Del 删除)
}

func (q *messageQueue) Push(s string) {
	q.items = append(q.items, s)
}

func (q *messageQueue) Pop() (string, bool) {
	if len(q.items) == 0 {
		return "", false
	}
	s := q.items[0]
	q.items = q.items[1:]
	if q.sel >= len(q.items) {
		q.sel = len(q.items) - 1
	}
	if q.sel < 0 {
		q.sel = 0
	}
	return s, true
}

// Remove 删除选中项(#44C):删后选中夹到相邻项。
func (q *messageQueue) Remove() bool {
	if len(q.items) == 0 || q.sel < 0 || q.sel >= len(q.items) {
		return false
	}
	q.items = append(q.items[:q.sel], q.items[q.sel+1:]...)
	if q.sel >= len(q.items) {
		q.sel = len(q.items) - 1
	}
	if q.sel < 0 {
		q.sel = 0
	}
	return true
}

func (q *messageQueue) Move(d int) {
	if len(q.items) == 0 {
		return
	}
	q.sel = ((q.sel+d)%len(q.items) + len(q.items)) % len(q.items)
}

func (q *messageQueue) Clear() {
	q.items = nil
	q.sel = 0
}

func (q *messageQueue) Len() int { return len(q.items) }

// Snapshot 返回队列项与选中下标的拷贝(展示用,不外泄内部切片)。
func (q *messageQueue) Snapshot() ([]string, int) {
	items := make([]string, len(q.items))
	copy(items, q.items)
	return items, q.sel
}

// ---- 以下 lineSource 的队列方法自 linesource.go 原样搬来,零逻辑改动 ----
// (评审 P1 拆分:AGENTS.md >800 行不再加新功能)

// EnqueueIfRunning #44C:忙时原子的「检查 + 入队」。若拆成 IsRunning →
// Enqueue 两步,读循环的检查与入队之间主循环可能正好走完
// SetRunning(false)+DrainQueue,消息落进一个本轮已无人消费的队列,
// 要等用户下一问才被吐出(评审 P1)。判定收进同一把锁,窗口即消失;
// 返回 false = 已不忙,调用方走普通提交通道。
func (s *lineSource) EnqueueIfRunning(text string) bool {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return false
	}
	s.queue.Push(text)
	items, sel := s.queue.Snapshot()
	s.mu.Unlock()
	if s.box != nil && s.box.InAlt() {
		s.box.ShowQueue(items, sel)
	} else {
		// 不在固定布局(无框主题、矮屏的 line-mode)没有队列行:预打的字裸回显在
		// 光标行,回车后另起一行留一句状态,说清它排上了、何时发送(#65)。
		fmt.Fprintf(s.out, "\n%s\n", statusTheme.RenderWhisper("  "+queueNote(len(items))))
	}
	return true
}

// queueNote 队列状态的文字(alt 的队列行与 line-mode 的状态行同一说法)。
func queueNote(n int) string {
	return fmt.Sprintf("已排队 %d 条 · 本轮结束后按序发送", n)
}

// QueueLen #44C:队列长度(忙时 ↑↓/Del 是否归队列用)。
func (s *lineSource) QueueLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queue.Len()
}

// QueueMove #44C:移动队列选中项。
func (s *lineSource) QueueMove(d int) {
	s.mu.Lock()
	s.queue.Move(d)
	items, sel := s.queue.Snapshot()
	s.mu.Unlock()
	if s.box != nil {
		s.box.ShowQueue(items, sel)
	}
}

// QueueDelete #44C:删除队列选中项。
func (s *lineSource) QueueDelete() {
	s.mu.Lock()
	ok := s.queue.Remove()
	items, sel := s.queue.Snapshot()
	s.mu.Unlock()
	if ok && s.box != nil {
		s.box.ShowQueue(items, sel)
	}
}

// DrainQueue #44C:回合结束取队头,由主循环作为下一问提交。
func (s *lineSource) DrainQueue() (string, bool) {
	s.mu.Lock()
	text, ok := s.queue.Pop()
	items, sel := s.queue.Snapshot()
	s.mu.Unlock()
	if s.box != nil {
		s.box.ShowQueue(items, sel)
	}
	return text, ok
}

// ClearQueue #44C:/new 清空队列并清底部预览。
func (s *lineSource) ClearQueue() {
	s.mu.Lock()
	s.queue.Clear()
	s.mu.Unlock()
	if s.box != nil {
		s.box.ShowQueue(nil, 0)
	}
}

// EchoQueued #65:排队消息真正发出去时按普通提交的形态回显——固定布局进
// transcript(输入框不动),line-mode 留一行「提示符 + 原文」。入队时不回显
// (见 dispatchLine)。由主循环消费队头时调用;只在 TTY(队列仅 TTY 使用)。
func (s *lineSource) EchoQueued(text string) {
	if strings.TrimSpace(text) == "" {
		return // 空行入队(忙时直接按 Enter):发送时不回显,与空闲时一致
	}
	if s.box != nil && s.box.InAlt() {
		s.box.Echo(text)
		return
	}
	prompt := statusTheme.RenderPrompt()
	indent := strings.Repeat(" ", uniseg.StringWidth(tui.Strip(prompt)))
	fmt.Fprintf(s.out, "\n%s%s\n", prompt, strings.ReplaceAll(text, "\n", "\n"+indent))
}
