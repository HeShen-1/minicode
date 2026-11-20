package sessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
)

// SessionInfo 一行列表:ID 是 --resume 的 id(文件名 stem),
// StartedAt/Summary 两列以文件内真值为准(session_meta.started_at 与
// 首条带文本的 user 消息),文件名只做兜底——文件名摘要被消毒过,
// 时间戳只有秒级,人眼可辨靠真值列。
type SessionInfo struct {
	ID        string
	StartedAt time.Time
	Summary   string // 原首问摘要(降级为次行)
	Name      string // #58:rename 事件覆盖的显示名;空 = 未重命名
}

// List 列出 cwd 对应项目的历史会话,新 → 旧。
// 项目隔离靠 slug 目录(全路径小写、分隔符压 '-')。
func List(root, cwd string) ([]SessionInfo, error) {
	if root == "" {
		return nil, nil // 与写路径同款:根目录不可用 = 整个禁用,不扫相对路径
	}
	dir := filepath.Join(root, ProjectSlug(cwd))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil // 本项目还没有会话:空列表,不是错误
	}
	if err != nil {
		return nil, fmt.Errorf("读会话目录: %w", err)
	}
	rows := make([]SessionInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		rows = append(rows, readHead(filepath.Join(dir, entry.Name())))
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].StartedAt.Equal(rows[j].StartedAt) {
			return rows[i].StartedAt.After(rows[j].StartedAt)
		}
		return rows[i].ID > rows[j].ID
	})
	return rows, nil
}

// readHead 读事件流真值:session_meta 给 started_at,首条带文本的 user 消息
// 给首问,#58 的 rename 事件给显示名。rename 在文件尾部,故扫到 EOF;
// 首问只取第一次命中,不影响性能大头(不再遇到首问就早退)。
func readHead(path string) SessionInfo {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	info := SessionInfo{ID: stem, StartedAt: timestampFromStem(stem), Summary: summaryFromStem(stem)}
	f, err := os.Open(path)
	if err != nil {
		return info
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	gotSummary := false
	for sc.Scan() {
		raw := sc.Bytes()
		// 快路径(评审修复):事件行首个字段是 type——recorder 按结构体字段序
		// 序列化,Type 恒在首位。本函数只关心 session_meta / rename / message
		// 三类,其余行(turn_end/audit/…)按字节前缀跳过,不做 JSON 反序列化:
		// #58 起 rename 在文件尾、列表必须读全文件,逐行 unmarshal 是性能大头。
		// 副作用:不匹配三类前缀的损坏行被跳过而非中断扫描(残余风险不变——
		// 恰好以前缀开头的坏行仍按原语义 break)。
		if !eventPrefix(raw, "session_meta", "rename", "message") {
			continue
		}
		var ev event
		err = json.Unmarshal(raw, &ev)
		if err != nil {
			break // 损坏行:回落已知真值,列表永不因一个坏文件而失败
		}
		switch {
		case ev.Type == "session_meta" && ev.StartedAt != nil:
			info.StartedAt = *ev.StartedAt
		case ev.Type == "rename" && ev.RenameName != "":
			info.Name = ev.RenameName // 最后一条即当前名
		case !gotSummary && ev.Type == "message" && ev.Message != nil && ev.Message.Role == "user":
			// 首条带文本的 user 消息 = 首问真值。tool_result 也住 user 角色,
			// 但那是 BlockToolResult 不是 BlockText,天然不会误判。
			for _, b := range ev.Message.Blocks {
				if b.Type == llm.BlockText && strings.TrimSpace(b.Text) != "" {
					info.Summary = strings.TrimSpace(b.Text)
					gotSummary = true
					break
				}
			}
		}
	}
	return info
}

// eventPrefix 事件行是否以 {"type":"<name>"} 之一开头(readHead 的零反序列化
// 快路径;以 recorder 的字段序为准,手写的乱序 JSON 行会被当无关行跳过)。
func eventPrefix(line []byte, types ...string) bool {
	for _, t := range types {
		if bytes.HasPrefix(line, []byte(`{"type":"`+t+`"`)) {
			return true
		}
	}
	return false
}

// timestampFromStem 解析文件名前缀 "20060102-150405"(写入时按本地时区格式化)。
func timestampFromStem(stem string) time.Time {
	if len(stem) < 15 {
		return time.Time{}
	}
	t, err := time.ParseInLocation("20060102-150405", stem[:15], time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

// summaryFromStem 文件名兜底摘要:stem 去掉 "20060102-150405_" 前缀。
func summaryFromStem(stem string) string {
	if len(stem) > 16 && stem[15] == '_' {
		return stem[16:]
	}
	return stem
}
