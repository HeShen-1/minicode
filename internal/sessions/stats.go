// stats 子命令的数据层(#27):只读聚合,不新增任何存储。
// 数据源 = 现有会话事件流,逐文件重放取三类真值:session_meta.started_at
// (会话时间)、每 turn_end 的 usage(求和 = 该会话 token 消耗)、首条带文本
// 的 user 消息(摘要)。聚合本身是纯函数(Aggregate),文件扫描在这层。
package sessions

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HeShen-1/mini-agent/internal/llm"
)

// SessionStat 一场会话的统计载荷:重放一个会话文件得到的最小真值集合。
// 既是 CollectUsage 的产出,也是聚合结果里 Top 会话的行数据。
type SessionStat struct {
	ID        string // 会话 id(文件名 stem),与 sessions.List 同口径
	StartedAt time.Time
	Summary   string
	Input     int
	Output    int
}

// CollectUsage 扫 cwd 对应项目的会话目录,逐文件重放出统计载荷,新 → 旧。
// 汇报是旁路:坏文件(读不开/含非法行)整文件跳过并记一条警告,绝不 error、
// 绝不 panic;本项目还没有会话目录时返回空集,不是错误——与 List 同口径。
func CollectUsage(root, cwd string) ([]SessionStat, []string, error) {
	if root == "" {
		return nil, nil, nil // 与写路径同款:根目录不可用 = 整个禁用,不扫相对路径
	}
	dir := filepath.Join(root, ProjectSlug(cwd))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil // 本项目还没有会话:空集,不是错误
	}
	if err != nil {
		return nil, nil, fmt.Errorf("读会话目录: %w", err)
	}
	recs := make([]SessionStat, 0, len(entries))
	var warns []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		rec, err := collectFile(path)
		if err != nil {
			warns = append(warns, fmt.Sprintf("[stats] 跳过损坏的会话文件 %s: %v", entry.Name(), err))
			continue
		}
		recs = append(recs, rec)
	}
	sort.Slice(recs, func(i, j int) bool {
		if !recs[i].StartedAt.Equal(recs[j].StartedAt) {
			return recs[i].StartedAt.After(recs[j].StartedAt)
		}
		return recs[i].ID > recs[j].ID
	})
	return recs, warns, nil
}

// collectFile 整文件重放一场会话的统计真值。任何一行不是合法 JSON = 文件损坏,
// 报错交由调用方整文件跳过;合法但语义无关的事件(如 permission 类)自然忽略。
func collectFile(path string) (SessionStat, error) {
	stem := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	rec := SessionStat{ID: stem, StartedAt: timestampFromStem(stem), Summary: summaryFromStem(stem)}
	f, err := os.Open(path)
	if err != nil {
		return rec, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024) // write_file 的消息行可以很大
	line := 0
	gotSummary := false // 文件名兜底摘要只在重放没找到首问时保留
	for sc.Scan() {
		line++
		var ev event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			return rec, fmt.Errorf("第 %d 行不是合法事件: %w", line, err)
		}
		switch {
		case ev.Type == "session_meta" && ev.StartedAt != nil:
			rec.StartedAt = *ev.StartedAt
		case ev.Type == "turn_end" && ev.Usage != nil:
			rec.Input += ev.Usage.Input
			rec.Output += ev.Usage.Output
		case !gotSummary && ev.Type == "message" && ev.Message != nil && ev.Message.Role == "user":
			// 首条带文本的 user 消息 = 首问真值(与 List 的 readHead 同款判定:
			// tool_result 虽住 user 角色,但那是 BlockToolResult 不是 BlockText)。
			for _, b := range ev.Message.Blocks {
				if b.Type == llm.BlockText && strings.TrimSpace(b.Text) != "" {
					rec.Summary = strings.TrimSpace(b.Text)
					gotSummary = true
					break
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return rec, fmt.Errorf("读事件流: %w", err)
	}
	return rec, nil
}

// Aggregate 把逐会话统计载荷折成报表数据(纯函数,无 IO):总览 = 会话数 +
// 累计 in/out tokens + 最早 → 最近会话时间范围。窗口按本地自然日计,
// 含今天,共 days 天;窗口外的会话不进任何一列。
func Aggregate(records []SessionStat, now time.Time, days int) Stats {
	var st Stats
	for _, r := range records {
		if r.StartedAt.IsZero() {
			continue // 时间真值缺失(文件名也解不出):无从归窗,不进报表
		}
		st.Sessions++
		st.Input += r.Input
		st.Output += r.Output
		if st.Earliest.IsZero() || r.StartedAt.Before(st.Earliest) {
			st.Earliest = r.StartedAt
		}
		if r.StartedAt.After(st.Latest) {
			st.Latest = r.StartedAt
		}
	}
	return st
}

// Stats stats 子命令的报表数据(纯数据,渲染在 cmd 层)。
type Stats struct {
	Sessions int
	Input    int
	Output   int
	Earliest time.Time
	Latest   time.Time
}
