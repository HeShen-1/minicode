// rewind.go — #51 /undo /redo 的内存栈与快照恢复。
// 事件流保持 append-only:每次提问结束/撤销/重做都追加一条 rewind 检查点,
// 重放只看最后一条决定有效历史与累计口径。
package main

import (
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

const rewindDepth = 10

type rewindSnapshot struct {
	messages []llm.Message
	reads    map[string]bool
	status   statusState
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

// realignTop 在压缩改写历史后重新对齐栈顶快照(评审 #14):undo 的 keep 必须
// 指向事件流 splice 视图上的同一逻辑位置——快照若还停在压缩前的长度,
// --resume 重放时 keep 越过 splice 后长度,被撤销的一问原样复活。
func (s *rewindStack) realignTop(messages []llm.Message, reads *tools.ReadTracker, status statusState) {
	if len(s.items) == 0 {
		return
	}
	s.items[len(s.items)-1] = snapshotRewind(messages, reads, status)
}

func snapshotRewind(messages []llm.Message, reads *tools.ReadTracker, status statusState) rewindSnapshot {
	return rewindSnapshot{
		messages: append([]llm.Message(nil), messages...),
		reads:    reads.Snapshot(),
		status:   status,
	}
}

// restoreRewind 就地恢复历史/登记簿/状态行(#51):reads 用快照重建(#20 路径对齐),
// 权限 always-allow grants 不在快照里——它们是用户行为,撤销对话不该收回。
func restoreRewind(messages *[]llm.Message, reads *tools.ReadTracker, status *statusState, snap rewindSnapshot) {
	*messages = append([]llm.Message(nil), snap.messages...)
	reads.Reset()
	for p := range snap.reads {
		reads.Mark(p)
	}
	*status = snap.status
}
