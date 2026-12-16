package sessions

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/HeShen-1/minicode/internal/llm"
)

// Replay 是 resume 的纯函数核心(seam 4,#14):事件流 → []llm.Message。
// message 事件原样进历史(写入端就是 IR 内嵌,unmarshal 即得,零转换层);
// compact 事件按 [from,to) 切片拼接替换消息;其余事件(session_meta /
// turn_start / turn_end)对历史无贡献,跳过。文件里任何工具调用都不会在这里
// 执行——重放只重建对话,副作用永远来自磁盘上已发生的现实。
func Replay(r io.Reader) ([]llm.Message, error) {
	state, err := ReplayWithDiagnostics(r)
	for _, warning := range state.Warnings {
		fmt.Fprintf(os.Stderr, "[sessions] %s\n", warning)
	}
	return state.Messages, err
}

type ReplayState struct {
	Messages       []llm.Message
	Warnings       []string
	Usage          llm.Usage
	UserTurns      int
	ManualAttempts int
	recoveredTail  bool
	checkpointed   bool
}

// ReplayWithDiagnostics 让宿主自行呈现恢复警告。
func ReplayWithDiagnostics(r io.Reader) (ReplayState, error) {
	var state ReplayState
	var msgs []llm.Message
	var root *os.Root
	if f, ok := r.(*os.File); ok {
		if dir, err := os.OpenRoot(filepath.Dir(f.Name())); err == nil {
			root = dir
			defer root.Close()
		}
	}
	var legacyUsage, auditedUsage llm.Usage
	var hasAudit bool
	keep := -1 // 最后一条 rewind 标记决定有效消息数。
	reader := newEventReader(r)
	var ev event
	for reader.next(&ev) {
		line := reader.line
		restoreImages(root, &ev, func(err error) {
			state.Warnings = append(state.Warnings, fmt.Sprintf("line %d: %v", line, err))
		})
		switch ev.Type {
		case "message":
			if ev.Message == nil {
				return state, fmt.Errorf("第 %d 行 message 事件缺载荷", line)
			}
			msgs = append(msgs, *ev.Message)
			if ev.Message.Role == "user" && len(ev.Message.Blocks) > 0 && ev.Message.Blocks[0].Type != llm.BlockToolResult {
				state.UserTurns++
				state.ManualAttempts = 0
			}
		case "request_audit":
			hasAudit = true
		case "turn_end":
			if !hasAudit && ev.Usage != nil {
				addReplayUsage(&legacyUsage, *ev.Usage)
			}
		case "usage_audit":
			var row UsageAuditEvent
			if json.Unmarshal(ev.Audit, &row) == nil {
				hasAudit = true
				state.UserTurns = max(state.UserTurns, row.UserTurn)
				if row.ModelTurn == 0 && row.UserTurn == state.UserTurns {
					state.ManualAttempts = max(state.ManualAttempts, row.Attempt)
				}
				addReplayUsage(&auditedUsage, llm.Usage{
					Input: countValue(row.Input), InputKnown: row.Input != nil,
					Output: countValue(row.Output), OutputKnown: row.Output != nil,
					CacheRead: countValue(row.CacheRead), CacheReadKnown: row.CacheRead != nil,
					CacheCreation: countValue(row.CacheWrite), CacheCreationKnown: row.CacheWrite != nil,
				})
			}
		case "compact":
			spliced, err := splice(msgs, ev)
			if err != nil {
				return state, fmt.Errorf("第 %d 行 compact 事件: %w", line, err)
			}
			msgs = spliced
		case "rewind": // #51:回退只声明有效前缀,历史行照旧保留在文件里
			keep = ev.RewindKeep
			if !hasAudit {
				legacyUsage = rewindUsage(ev)
			}
		case "restore": // #53 B:undo/redo 恢复态整段直存——此后以它为真值,
			// 更早 rewind 标记的 keep 不再权威(否则进程崩溃在 restore 与下一
			// 条检查点之间时,会按旧条数把恢复态误截)。
			if ev.Messages == nil {
				return state, fmt.Errorf("第 %d 行 restore 事件缺载荷", line)
			}
			msgs = append(msgs[:0], ev.Messages...)
			keep = -1
			if !hasAudit {
				legacyUsage = rewindUsage(ev)
			}
		}
	}
	if reader.err != nil {
		return state, fmt.Errorf("读事件流: %w", reader.err)
	}
	if keep >= 0 && keep < len(msgs) { // 最后一条标记决定当前有效历史
		msgs = msgs[:keep]
	}
	state.Warnings = append(state.Warnings, reader.warnings...)
	state.recoveredTail = reader.recoveredTail
	state.checkpointed = keep >= 0
	state.Messages = msgs
	state.Usage = legacyUsage
	addReplayUsage(&state.Usage, auditedUsage)
	return state, nil
}

func rewindUsage(ev event) llm.Usage {
	return llm.Usage{Input: ev.RewindIn, Output: ev.RewindOut, CacheRead: ev.RewindCacheRead, CacheCreation: ev.RewindCacheCreation}
}

func countValue(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}

func addReplayUsage(total *llm.Usage, delta llm.Usage) {
	total.Input += delta.Input
	total.Output += delta.Output
	total.CacheRead += delta.CacheRead
	total.CacheCreation += delta.CacheCreation
	total.InputKnown = total.InputKnown || delta.InputKnown || delta.Input > 0
	total.OutputKnown = total.OutputKnown || delta.OutputKnown || delta.Output > 0
	total.CacheReadKnown = total.CacheReadKnown || delta.CacheReadKnown || delta.CacheRead > 0
	total.CacheCreationKnown = total.CacheCreationKnown || delta.CacheCreationKnown || delta.CacheCreation > 0
}

// splice 把 compact 事件落实为历史替换:msgs[:from] + replacement + msgs[to:]。
// 范围越界 = 文件损坏,显式报错绝不静默吞。
func splice(msgs []llm.Message, ev event) ([]llm.Message, error) {
	if ev.Replaced == nil {
		return nil, fmt.Errorf("缺 replaced 范围")
	}
	from, to := ev.Replaced.From, ev.Replaced.To
	if from < 0 || to < from || to > len(msgs) {
		return nil, fmt.Errorf("范围 [%d,%d) 越界(当前历史 %d 条)", from, to, len(msgs))
	}
	out := make([]llm.Message, 0, from+len(ev.Messages)+len(msgs)-to)
	out = append(out, msgs[:from]...)
	out = append(out, ev.Messages...)
	out = append(out, msgs[to:]...)
	return out, nil
}

// ReadPaths 从事件流派生 read-before-edit 状态(#20,纯函数 seam):
// 重放历史,收集全部 read_file 工具调用的 path 参数。--resume 靠它继承
// "该文件读过"的会话状态。compact 已替换掉的历史不算数——resume 后模型
// 看不见的读取就该重新 read(edit_file 的拒绝文案会指路),这是设计不是丢失。
func ReadPaths(r io.Reader) (map[string]bool, error) {
	msgs, err := Replay(r)
	if err != nil {
		return nil, err
	}
	return readPaths(msgs), nil
}

func (s ReplayState) ReadPaths() map[string]bool {
	reads := make(map[string]bool)
	pending := make(map[string]string)
	for _, m := range s.Messages {
		for _, b := range m.Blocks {
			switch {
			case b.Type == llm.BlockToolCall && b.Name == "read_file":
				pending[b.ID], _ = b.Input["path"].(string)
			case b.Type == llm.BlockToolResult:
				if path := pending[b.ID]; path != "" && !b.IsError {
					reads[path] = true
				}
				delete(pending, b.ID)
			}
		}
	}
	return reads
}

func readPaths(msgs []llm.Message) map[string]bool {
	reads := make(map[string]bool)
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type != llm.BlockToolCall || b.Name != "read_file" {
				continue
			}
			if p, ok := b.Input["path"].(string); ok && p != "" {
				reads[p] = true
			}
		}
	}
	return reads
}
