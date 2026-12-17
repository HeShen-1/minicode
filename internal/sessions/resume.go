package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HeShen-1/minicode/internal/llm"
)

// StaleHintText 过时提示(#14 决议原文):resume 后上一会话的工具副作用
// 不会重跑,磁盘上的现实可能已经和当时看到的不一样——模型必须先 read 再动手。
const StaleHintText = "[系统提示] 工具结果可能过时,动手前先 read 确认"

// StaleHintMessage 过时提示的消息形态:以 user 角色挂在重建历史的末尾
// (anthropic 协议 messages 里没有 system 角色,系统级注入走带 [系统提示]
// 标记的 user 消息)。仅注入内存历史,不落盘——每次 resume 都重新注入。
func StaleHintMessage() llm.Message {
	return llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: StaleHintText}}}
}

// Resume 按 id 恢复会话:定位文件(完整 stem / stem.jsonl / 唯一前缀)→
// 事件重放 → 裁掉中断留下的悬尾 tool_call → 挂过时提示。
// 返回的历史只进内存不重放工具——上一会话的副作用绝不重跑(#14 决议)。
func Resume(root, cwd, id string) ([]llm.Message, error) {
	if root == "" {
		return nil, fmt.Errorf("会话根目录不可用(HOME 未解析),无法 resume")
	}
	path, err := ResolvePath(root, cwd, id)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开会话文件: %w", err)
	}
	defer f.Close()
	msgs, err := Replay(f)
	if err != nil {
		return nil, fmt.Errorf("重放 %s: %w", filepath.Base(path), err)
	}
	msgs = trimDanglingToolCalls(msgs)
	return append(msgs, StaleHintMessage()), nil
}

// ResumeAdopted validates and replays a session before switching the active recorder.
func (r *Recorder) ResumeAdopted(cwd, id string) (ReplayState, error) {
	root := r.root
	if id == "latest" {
		id = Latest(root, cwd)
		if id == "" {
			return ReplayState{}, fmt.Errorf("no session to continue in this workspace")
		}
	}
	path, err := ResolvePath(root, cwd, id)
	if err != nil {
		return ReplayState{}, err
	}
	var state ReplayState
	err = r.adopt(path, func(f *os.File) (bool, error) {
		var err error
		state, err = ReplayWithDiagnostics(f)
		return state.recoveredTail, err
	})
	if err != nil {
		return state, err
	}
	trimmed := trimDanglingToolCalls(state.Messages)
	if state.checkpointed || len(trimmed) != len(state.Messages) {
		state.Messages = trimmed
		state.clampUndoInvalidations(len(trimmed))
		r.Restore(trimmed, state.UserTurns, state.Usage.Input, state.Usage.Output, state.Usage.CacheRead, state.Usage.CacheCreation)
	}
	return state, nil
}

// trimDanglingToolCalls 裁掉末尾悬空的 assistant tool_call:Ctrl-C 中断
// 会让会话停在"调用了工具但结果没回填"的状态,直发 API 必被拒。
// 只裁尾部——中段的历史是已完成的对话,保持与原会话一致。
func trimDanglingToolCalls(msgs []llm.Message) []llm.Message {
	for len(msgs) > 0 {
		last := msgs[len(msgs)-1]
		if last.Role != "assistant" {
			break
		}
		dangling := false
		for _, b := range last.Blocks {
			if b.Type == llm.BlockToolCall {
				dangling = true
				break
			}
		}
		if !dangling {
			break
		}
		msgs = msgs[:len(msgs)-1]
	}
	return msgs
}

// ResolvePath 把 --resume 的 id 解析成会话文件路径:id 是会话文件名去 .jsonl
// 的 stem,也接受带 .jsonl 后缀或唯一前缀(打时间戳前缀就能续最近那场)。
// 不存在与歧义都显式报错,绝不猜。
func ResolvePath(root, cwd, id string) (string, error) {
	name := strings.TrimSuffix(id, ".jsonl")
	if name == "" {
		return "", fmt.Errorf("会话 id 为空")
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("会话 id %q 含路径分隔符或 ..,拒绝解析(fail-safe)", id)
	}
	paths, err := sessionPaths(root, cwd)
	if err != nil {
		return "", err
	}
	var matches, ids, exact []string
	for _, path := range paths {
		stem := auditID(path)
		if stem == name {
			exact = append(exact, path)
			continue
		}
		if strings.HasPrefix(stem, name) {
			matches = append(matches, path)
			ids = append(ids, stem)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return "", fmt.Errorf("ambiguous session ID %q (%d matches)", name, len(exact))
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("会话 %q 不存在(minicode sessions 可列出本项目历史会话)", id)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("会话 id %q 有歧义,命中 %d 个:%s(多打几位消歧)", id, len(matches), strings.Join(ids, ", "))
	}
}
