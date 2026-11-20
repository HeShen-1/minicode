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

	"github.com/HeShen-1/minicode/internal/llm"
)

// SessionStat 一场会话的统计载荷:重放一个会话文件得到的最小真值集合。
// 既是 CollectUsage 的产出,也是聚合结果里 Top 会话的行数据。
type SessionStat struct {
	ID            string // 会话 id(文件名 stem),与 sessions.List 同口径
	StartedAt     time.Time
	Summary       string
	Model         string // session_meta 的模型真值(#33 /usage models 页按模型聚合)
	Input         int    // 总 prompt tokens(含 cache,口径由 llm.Usage.Input 定)
	Output        int
	CacheRead     int // 缓存命中(#39);只展示,不参与 Input/Output 求和
	CacheCreation int // 缓存写入(#39);同上
}

// CollectUsage 扫 cwd 对应项目的会话目录,逐文件重放出统计载荷,新 → 旧。
// 汇报是旁路:坏文件(读不开/含非法行)整文件跳过并记一条警告,绝不 error、
// 绝不 panic;本项目还没有会话目录时返回空集,不是错误——与 List 同口径。
//
// Input 口径(#39):新会话 = 总 prompt tokens(anthropic 含 cache 三项之和,
// openai-compat = prompt_tokens);旧会话(#39 之前)的 anthropic 行只记了
// input_tokens、不含 cache——旧数据没落盘就无法回填,跨口径聚合时旧会话
// 的 Input 系统性偏低,这是数据边界,不是聚合 bug。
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
			if ev.Model != "" {
				rec.Model = ev.Model
			}
		case ev.Type == "rewind": // #51:最后一条标记重置累计口径,丢弃回退段的重复计数
			rec.Input = ev.RewindIn
			rec.Output = ev.RewindOut
			rec.CacheRead = ev.RewindCacheRead
			rec.CacheCreation = ev.RewindCacheCreation
		case ev.Type == "restore": // #53 B:恢复态的绝对口径,与 rewind 标记同款消费
			rec.Input = ev.RewindIn
			rec.Output = ev.RewindOut
			rec.CacheRead = ev.RewindCacheRead
			rec.CacheCreation = ev.RewindCacheCreation
		case ev.Type == "turn_end" && ev.Usage != nil:
			rec.Input += ev.Usage.Input
			rec.Output += ev.Usage.Output
			rec.CacheRead += ev.Usage.CacheRead
			rec.CacheCreation += ev.Usage.CacheCreation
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

// Aggregate 把逐会话统计载荷折成报表数据(纯函数,无 IO):--days 是整个
// 报表的窗口(总览/按天/Top 同一过滤),按自然日计、含今天共 days 天;
// 窗口外(或时间真值缺失)的会话不进任何一列。
func Aggregate(records []SessionStat, now time.Time, days int) Stats {
	if days < 1 {
		days = 1 // 防御:CLI 层已校验,纯函数自身也不允许空窗口
	}
	today := midnightOfDay(now)
	windowStart := today.AddDate(0, 0, -(days - 1))
	var st Stats
	byDay := map[string]*DayStat{}
	var top []SessionStat
	for _, r := range records {
		if r.StartedAt.IsZero() {
			continue // 时间真值缺失(文件名也解不出):无从归窗,不进报表
		}
		date := midnightOfDay(r.StartedAt)
		if date.Before(windowStart) || date.After(today) {
			continue // 窗口外:总览/按天/Top 全部排除
		}
		st.Sessions++
		st.Input += r.Input
		st.Output += r.Output
		st.CacheRead += r.CacheRead
		st.CacheCreation += r.CacheCreation
		if st.Earliest.IsZero() || r.StartedAt.Before(st.Earliest) {
			st.Earliest = r.StartedAt
		}
		if r.StartedAt.After(st.Latest) {
			st.Latest = r.StartedAt
		}
		key := date.Format("2006-01-02")
		day := byDay[key]
		if day == nil {
			day = &DayStat{Date: date}
			byDay[key] = day
		}
		day.Sessions++
		day.Input += r.Input
		day.Output += r.Output
		day.CacheRead += r.CacheRead
		day.CacheCreation += r.CacheCreation
		top = append(top, r)
	}
	for _, d := range byDay {
		st.Days = append(st.Days, *d)
	}
	sort.Slice(top, func(i, j int) bool {
		ti, tj := top[i].Input+top[i].Output, top[j].Input+top[j].Output
		if ti != tj {
			return ti > tj
		}
		return top[i].StartedAt.After(top[j].StartedAt)
	})
	if len(top) > 5 {
		top = top[:5]
	}
	st.Top = top
	sort.Slice(st.Days, func(i, j int) bool {
		return st.Days[i].Date.After(st.Days[j].Date)
	})
	return st
}

// midnightOfDay 返回 t 所在自然日的零点,t 自带时区:窗口与归桶同一口径,
// 不偷偷换时区——会话时间来自写入时的时区,自然日按它自己算。
func midnightOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// Stats stats 子命令的报表数据(纯数据,渲染在 cmd 层)。
type Stats struct {
	Sessions      int
	Input         int
	Output        int
	CacheRead     int
	CacheCreation int
	Earliest      time.Time
	Latest        time.Time
	Days          []DayStat
	Top           []SessionStat
}

// DayStat 按天表的一行:日期 + 当天会话数与 token 求和。
type DayStat struct {
	Date          time.Time
	Sessions      int
	Input         int
	Output        int
	CacheRead     int
	CacheCreation int
}
