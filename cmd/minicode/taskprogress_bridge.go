// taskprogress_bridge.go — #49 把 task.Progress 接到进度块 + 主会话事件流。
package main

import (
	"fmt"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/sessions"
)

// taskProgressBridge 实现 task.Progress(#49):显示走 toolView(plain/管道自动
// no-op),主会话事件流写节流的 task_progress 摘要(≥2s 一条);子会话 JSONL 不变。
type taskProgressBridge struct {
	tv   *toolView
	rec  *sessions.Recorder
	mu   sync.Mutex
	last map[int]time.Time
	turn map[int]int
}

func newTaskProgressBridge(tv *toolView, rec *sessions.Recorder) *taskProgressBridge {
	return &taskProgressBridge{tv: tv, rec: rec, last: make(map[int]time.Time), turn: make(map[int]int)}
}

func (b *taskProgressBridge) Started(id int, prompt string) { b.tv.TaskStart(id, prompt) }

func (b *taskProgressBridge) Turn(id, turn int) {
	b.mu.Lock()
	b.turn[id] = turn
	b.mu.Unlock()
	b.tv.TaskTurn(id, turn)
	b.emit(id, turn, fmt.Sprintf("turn %d", turn))
}

func (b *taskProgressBridge) Tool(id int, name string, input map[string]any) {
	b.tv.TaskTool(id, name, input)
	summary := name
	if c, ok := input["command"].(string); ok && c != "" {
		summary = name + " " + c
	}
	b.mu.Lock()
	turn := b.turn[id]
	b.mu.Unlock()
	b.emit(id, turn, summary)
}

func (b *taskProgressBridge) Done(id int, report string, isErr, truncated bool) {
	b.tv.TaskDone(id, report, isErr, truncated)
	b.emit(id, b.turnOf(id), "完成")
}

func (b *taskProgressBridge) Cancelled(id int) {
	b.tv.TaskCancel(id)
	b.emit(id, b.turnOf(id), "已取消")
}

func (b *taskProgressBridge) turnOf(id int) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.turn[id]
}

// emit ≥2s 一条(#49):高频工具节点合并,避免事件流被进度摘要灌满。
func (b *taskProgressBridge) emit(id, turn int, summary string) {
	b.mu.Lock()
	now := time.Now()
	if last, ok := b.last[id]; ok && now.Sub(last) < 2*time.Second {
		b.mu.Unlock()
		return
	}
	b.last[id] = now
	b.mu.Unlock()
	b.rec.TaskProgress(id, turn, clipText(summary, 80))
}
