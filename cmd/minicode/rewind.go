// rewind.go — #51 /undo /redo 的内存栈与快照恢复 + repl 侧的撤销控制面
// (rewindCtl,拆自 repl.go)。事件流保持 append-only:每次提问结束/撤销/
// 重做都追加检查点或 restore 事件,重放只看最后一条决定有效历史与累计口径。
package main

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

const rewindDepth = 10

type rewindSnapshot struct {
	messages []llm.Message
	reads    map[string]bool
	status   statusbar.State
}

type rewindStack struct{ items []rewindSnapshot }

func (s *rewindStack) push(v rewindSnapshot) {
	s.items = append(s.items, v)
	if len(s.items) > rewindDepth {
		s.items = s.items[len(s.items)-rewindDepth:]
	}
}

func (s *rewindStack) pop() (rewindSnapshot, bool) {
	if len(s.items) == 0 {
		return rewindSnapshot{}, false
	}
	v := s.items[len(s.items)-1]
	s.items = s.items[:len(s.items)-1]
	return v, true
}

// snapshotRewind 把当前历史/登记簿/状态行冻成快照(#51)。快照永远是「提问前」
// 原貌——#53 B 起 undo/redo 落 restore 事件(恢复态整段直存),压缩 splice
// 不再需要对齐条数,快照无需随压缩改写:undo 连同本问触发的压缩一起回到提问前。

func snapshotRewind(messages []llm.Message, reads *tools.ReadTracker, status statusbar.State) rewindSnapshot {
	return rewindSnapshot{
		messages: append([]llm.Message(nil), messages...),
		reads:    reads.Snapshot(),
		status:   status,
	}
}

// restoreRewind 就地恢复历史/登记簿/状态行(#51):reads 用快照重建(#20 路径对齐),
// 权限 always-allow grants 不在快照里——它们是用户行为,撤销对话不该收回。
func restoreRewind(messages *[]llm.Message, reads *tools.ReadTracker, status *statusbar.State, snap rewindSnapshot) {
	*messages = append([]llm.Message(nil), snap.messages...)
	reads.Reset()
	for p := range snap.reads {
		reads.Mark(p)
	}
	*status = snap.status
}

// rewindCtl 把 repl 的 undo/redo 控制面收成一个类型(#51 栈 + #53 B restore
// 事件):记录器与状态指针构造时注入,方法与原 repl 闭包逐行同义。拆自
// repl.go(AGENTS 模块规模:超过 800 行不加新功能,先拆再继续)。
// undo 不碰文件系统、不收回权限授权——那是用户行为,不是对话状态。
type rewindCtl struct {
	rec      *sessions.Recorder
	messages *[]llm.Message
	reads    *tools.ReadTracker
	status   *statusbar.State
	refresh  func() // 状态行快照刷新(undo/redo 后立即生效)

	undoStack rewindStack
	redoStack rewindStack
}

func newRewindCtl(rec *sessions.Recorder, messages *[]llm.Message, reads *tools.ReadTracker, status *statusbar.State, refresh func()) *rewindCtl {
	return &rewindCtl{rec: rec, messages: messages, reads: reads, status: status, refresh: refresh}
}

// checkpoint 每问结束追加 rewind 检查点:计数是绝对口径,stats/预览共用消费。
func (c *rewindCtl) checkpoint() {
	c.rec.Checkpoint(len(*c.messages), c.status.Turn, c.status.TokensIn, c.status.TokensOut,
		c.status.CacheRead, c.status.CacheCreation)
}

// push 提问前压入撤销快照;新问清空 redo 栈(队列里的待处理项不受影响)。
func (c *rewindCtl) push() {
	c.undoStack.push(snapshotRewind(*c.messages, c.reads, *c.status))
	c.redoStack = rewindStack{}
}

// reset 换会话(--resume / /continue 重建历史)时清栈:撤销的起点重新算。
func (c *rewindCtl) reset() {
	c.undoStack, c.redoStack = rewindStack{}, rewindStack{}
}

// undo 撤销最近一问。#53 B:落 restore 事件(恢复态整段直存),不再用条数
// 检查点——compact 会 splice 改写历史,条数跨压缩必错位;直存让 --resume
// 重放与内存态逐消息相等。
func (c *rewindCtl) undo() string {
	snap, ok := c.undoStack.pop()
	if !ok {
		return ""
	}
	c.redoStack.push(snapshotRewind(*c.messages, c.reads, *c.status))
	restoreRewind(c.messages, c.reads, c.status, snap)
	c.rec.Restore(*c.messages, c.status.Turn, c.status.TokensIn, c.status.TokensOut,
		c.status.CacheRead, c.status.CacheCreation)
	c.refresh()
	return fmt.Sprintf("已撤销最近一问,历史回到 %d 条消息(turn %d)。文件系统改动不回滚,请配合 git 检查点;会话内 always-allow 授权保留。",
		len(*c.messages), c.status.Turn)
}

// redo 重做被撤销的一问(redo 后再 undo 仍成立);restore 事件同 undo。
func (c *rewindCtl) redo() string {
	snap, ok := c.redoStack.pop()
	if !ok {
		return ""
	}
	c.undoStack.push(snapshotRewind(*c.messages, c.reads, *c.status))
	restoreRewind(c.messages, c.reads, c.status, snap)
	c.rec.Restore(*c.messages, c.status.Turn, c.status.TokensIn, c.status.TokensOut,
		c.status.CacheRead, c.status.CacheCreation)
	c.refresh()
	return fmt.Sprintf("已重做一问,历史恢复到 %d 条消息(turn %d)。", len(*c.messages), c.status.Turn)
}
