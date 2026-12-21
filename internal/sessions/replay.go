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

type undoReadInvalidation struct {
	atMsg int
	paths []string
}

type ReplayState struct {
	Messages          []llm.Message
	Warnings          []string
	Usage             llm.Usage
	UserTurns         int
	ManualAttempts    int
	recoveredTail     bool
	checkpointed      bool
	cwd               string
	undoInvalidations []undoReadInvalidation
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
		case "session_meta":
			if ev.Cwd != "" {
				state.cwd = ev.Cwd
			}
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
			if len(state.undoInvalidations) > 0 && ev.Replaced != nil {
				from, to := ev.Replaced.From, ev.Replaced.To
				delta := len(ev.Messages) - (to - from)
				for i := range state.undoInvalidations {
					cut := state.undoInvalidations[i].atMsg
					switch {
					case cut >= to:
						state.undoInvalidations[i].atMsg = cut + delta
					case cut > from:
						state.undoInvalidations[i].atMsg = from + len(ev.Messages)
					}
				}
			}
			msgs = spliced
		case "audit_undo":
			var u UndoAuditEvent
			if json.Unmarshal(ev.Audit, &u) == nil && (len(u.Restored) > 0 || len(u.Removed) > 0) {
				paths := make([]string, 0, len(u.Restored)+len(u.Removed))
				paths = append(paths, u.Restored...)
				paths = append(paths, u.Removed...)
				state.undoInvalidations = append(state.undoInvalidations, undoReadInvalidation{
					atMsg: len(msgs),
					paths: paths,
				})
			}
		case "read_invalidated":
			if ev.InvalidatedPath != "" {
				at := len(msgs)
				// 若当前尾部消息是刚发出的 assistant tool_call（如并批 read_file + task），
				// 将失效边界置于该批次的 tool_result 之后，避免同批 read_file 复活旧读授权。
				if at > 0 && hasToolCallBlock(msgs[at-1]) {
					at++
				}
				state.undoInvalidations = append(state.undoInvalidations, undoReadInvalidation{
					atMsg: at,
					paths: []string{ev.InvalidatedPath},
				})
			}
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
			// 恢复点（含 ResumeAdopted 裁剪悬空 tool_call 后写入的 restore）绝不能抹去此前已落盘的 audit_undo 失效边界，
			// 将既有失效点夹紧到新消息长度，保证二次恢复不会复活回滚前的旧 read_file 授权。
			state.clampUndoInvalidations(len(msgs))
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
		state.clampUndoInvalidations(len(msgs))
	}
	state.Warnings = append(state.Warnings, reader.warnings...)
	state.recoveredTail = reader.recoveredTail
	state.checkpointed = keep >= 0
	state.Messages = msgs
	state.Usage = legacyUsage
	addReplayUsage(&state.Usage, auditedUsage)
	return state, nil
}

func hasToolCallBlock(m llm.Message) bool {
	if m.Role != "assistant" {
		return false
	}
	for _, b := range m.Blocks {
		if b.Type == llm.BlockToolCall {
			return true
		}
	}
	return false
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
	state, err := ReplayWithDiagnostics(r)
	for _, warning := range state.Warnings {
		fmt.Fprintf(os.Stderr, "[sessions] %s\n", warning)
	}
	if err != nil {
		return nil, err
	}
	return readPaths(state.Messages, state.cwd, state.undoInvalidations), nil
}

func (s *ReplayState) clampUndoInvalidations(msgLen int) {
	for i := range s.undoInvalidations {
		if s.undoInvalidations[i].atMsg > msgLen {
			s.undoInvalidations[i].atMsg = msgLen
		}
	}
}

// ResolveReadPaths 按事件时间顺序重放 read_file 成功结果与 audit_undo 失效记录；
// 调用方注入路径规范化解析器（如 tools.ResolveIn）即可同步消除符号链接别名；
// 若某条已回滚路径无法安全解析，采用 fail-closed 清空已读集合，绝不复活旧读授权。
func (s ReplayState) ResolveReadPaths(resolve func(string) (string, error)) map[string]bool {
	reads := make(map[string]bool)
	pending := make(map[string]string)
	invIdx := 0
	applyDueInvalidations := func(pos int, drainAll bool) {
		for invIdx < len(s.undoInvalidations) && (drainAll || s.undoInvalidations[invIdx].atMsg <= pos) {
			for _, p := range s.undoInvalidations[invIdx].paths {
				key, err := resolve(p)
				if err != nil || key == "" {
					clear(reads)
					continue
				}
				delete(reads, key)
			}
			invIdx++
		}
	}

	for msgIdx, m := range s.Messages {
		applyDueInvalidations(msgIdx, false)
		for _, b := range m.Blocks {
			switch {
			case b.Type == llm.BlockToolCall && b.Name == "read_file":
				pending[b.ID], _ = b.Input["path"].(string)
			case b.Type == llm.BlockToolResult:
				if path := pending[b.ID]; path != "" && !b.IsError {
					if key, err := resolve(path); err == nil && key != "" {
						reads[key] = true
					}
				}
				delete(pending, b.ID)
			}
		}
	}
	applyDueInvalidations(len(s.Messages), true)
	return reads
}

func (s ReplayState) ReadPaths() map[string]bool {
	readsByKey := make(map[string]string)
	pending := make(map[string]string)
	invIdx := 0
	applyDueInvalidations := func(pos int, drainAll bool) {
		for invIdx < len(s.undoInvalidations) && (drainAll || s.undoInvalidations[invIdx].atMsg <= pos) {
			for _, p := range s.undoInvalidations[invIdx].paths {
				if key := normalizeReadPathKey(s.cwd, p); key != "" {
					delete(readsByKey, key)
				}
			}
			invIdx++
		}
	}

	for msgIdx, m := range s.Messages {
		applyDueInvalidations(msgIdx, false)
		for _, b := range m.Blocks {
			switch {
			case b.Type == llm.BlockToolCall && b.Name == "read_file":
				pending[b.ID], _ = b.Input["path"].(string)
			case b.Type == llm.BlockToolResult:
				if path := pending[b.ID]; path != "" && !b.IsError {
					if key := normalizeReadPathKey(s.cwd, path); key != "" {
						readsByKey[key] = path
					}
				}
				delete(pending, b.ID)
			}
		}
	}
	applyDueInvalidations(len(s.Messages), true)

	out := make(map[string]bool, len(readsByKey))
	for _, raw := range readsByKey {
		out[raw] = true
	}
	return out
}

func readPaths(msgs []llm.Message, cwd string, invalidations []undoReadInvalidation) map[string]bool {
	readsByKey := make(map[string]string)
	invIdx := 0
	applyDueInvalidations := func(pos int, drainAll bool) {
		for invIdx < len(invalidations) && (drainAll || invalidations[invIdx].atMsg <= pos) {
			for _, p := range invalidations[invIdx].paths {
				if key := normalizeReadPathKey(cwd, p); key != "" {
					delete(readsByKey, key)
				}
			}
			invIdx++
		}
	}
	for msgIdx, m := range msgs {
		applyDueInvalidations(msgIdx, false)
		for _, b := range m.Blocks {
			if b.Type != llm.BlockToolCall || b.Name != "read_file" {
				continue
			}
			if p, ok := b.Input["path"].(string); ok && p != "" {
				if key := normalizeReadPathKey(cwd, p); key != "" {
					readsByKey[key] = p
				}
			}
		}
	}
	applyDueInvalidations(len(msgs), true)

	out := make(map[string]bool, len(readsByKey))
	for _, raw := range readsByKey {
		out[raw] = true
	}
	return out
}

func normalizeReadPathKey(cwd, raw string) string {
	if raw == "" {
		return ""
	}
	p := raw
	if filepath.IsAbs(p) && cwd != "" {
		if rel, err := filepath.Rel(cwd, p); err == nil && filepath.IsLocal(rel) {
			p = rel
		}
	}
	return filepath.ToSlash(filepath.Clean(p))
}
