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

// snapshotRewind 把当前历史/登记簿/状态行冻成快照(#51)。快照永远是「提问前」
// 原貌——#53 B 起 undo/redo 落 restore 事件(恢复态整段直存),压缩 splice
// 不再需要对齐条数,快照无需随压缩改写:undo 连同本问触发的压缩一起回到提问前。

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
