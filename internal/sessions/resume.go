package sessions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HeShen-1/mini-agent/internal/llm"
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
	dir := filepath.Join(root, ProjectSlug(cwd))
	name := strings.TrimSuffix(id, ".jsonl")
	if name == "" {
		return "", fmt.Errorf("会话 id 为空")
	}
	// 路径成分一律拒绝(Review #11):合法 stem 是"时间戳_摘要",永不含
	// 路径分隔符或 "..";direct 分支的 stat 会顺着 ../ 逃出 slug 目录,
	// 这条路必须在任何 stat/枚举之前封死。
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return "", fmt.Errorf("会话 id %q 含路径分隔符或 ..,拒绝解析(fail-safe)", id)
	}
	direct := filepath.Join(dir, name+".jsonl")
	if st, err := os.Stat(direct); err == nil && !st.IsDir() {
		return direct, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("会话 %q 不存在(本项目还没有任何会话;先正常聊一场再看 sessions)", id)
		}
		return "", fmt.Errorf("读会话目录: %w", err)
	}
	var hits []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), ".jsonl")
		if stem == name || strings.HasPrefix(stem, name) {
			hits = append(hits, stem)
		}
	}
	switch len(hits) {
	case 0:
		return "", fmt.Errorf("会话 %q 不存在(mini-agent sessions 可列出本项目历史会话)", id)
	case 1:
		return filepath.Join(dir, hits[0]+".jsonl"), nil
	default:
		return "", fmt.Errorf("会话 id %q 有歧义,命中 %d 个:%s(多打几位消歧)", id, len(hits), strings.Join(hits, ", "))
	}
}
