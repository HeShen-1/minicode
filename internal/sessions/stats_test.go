package sessions

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
)

// writeUsageSession 写一场带 usage 的会话,与 REPL 同款事件序:session_meta +
// 首问 message + 每个 turn 的 turn_start + turn_end。
func writeUsageSession(t *testing.T, root, cwd, question string, startedAt time.Time, turns ...llm.Usage) {
	t.Helper()
	rec := New(root)
	rec.Open(Meta{Cwd: cwd, StartedAt: startedAt, Profile: "default", Model: "glm-5.3-flash"}, question)
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: question}}})
	for i, u := range turns {
		rec.TurnStart(i + 1)
		rec.TurnEnd(i+1, u)
	}
	rec.Close()
}

// stats 的数据源 = 逐文件重放事件流:session_meta.started_at 是会话时间真值,
// 每 turn_end 的 usage 求和是该会话的 token 消耗,首条带文本的 user 消息是摘要。
func TestCollectUsageSumsTurnEndUsage(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	q := "怎么解析 JSON 文件?"
	writeUsageSession(t, root, cwd, q,
		time.Date(2026, 11, 16, 15, 30, 45, 0, fixedTZ),
		llm.Usage{Input: 100, Output: 10},
		llm.Usage{Input: 50, Output: 5},
	)

	recs, warns, err := CollectUsage(root, cwd)
	if err != nil {
		t.Fatalf("CollectUsage: %v", err)
	}
	if len(warns) != 0 {
		t.Fatalf("干净文件不该有警告, got %v", warns)
	}
	if len(recs) != 1 {
		t.Fatalf("want 1 record, got %d: %+v", len(recs), recs)
	}
	r := recs[0]
	if r.Input != 150 || r.Output != 15 {
		t.Fatalf("usage 求和 = in %d / out %d, want 150 / 15", r.Input, r.Output)
	}
	if !r.StartedAt.Equal(time.Date(2026, 11, 16, 15, 30, 45, 0, fixedTZ)) {
		t.Fatalf("StartedAt 必须取自 session_meta, got %v", r.StartedAt)
	}
	if r.Summary != q {
		t.Fatalf("Summary 必须是首问真值, got %q", r.Summary)
	}
}

// 聚合是纯函数([]SessionStat → Stats):总览三件套 = 会话数、累计 in/out、
// 最早 → 最近会话时间范围。
func TestAggregateTotalsAndRange(t *testing.T) {
	now := time.Date(2026, 11, 17, 20, 0, 0, 0, fixedTZ)
	records := []SessionStat{
		{ID: "a", StartedAt: time.Date(2026, 11, 10, 9, 0, 0, 0, fixedTZ), Summary: "q1", Input: 1000, Output: 400},
		{ID: "b", StartedAt: time.Date(2026, 11, 12, 14, 30, 0, 0, fixedTZ), Summary: "q2", Input: 2000, Output: 600},
		{ID: "c", StartedAt: time.Date(2026, 11, 15, 18, 0, 0, 0, fixedTZ), Summary: "q3", Input: 500, Output: 100},
	}

	st := Aggregate(records, now, 30)

	if st.Sessions != 3 {
		t.Fatalf("Sessions = %d, want 3", st.Sessions)
	}
	if st.Input != 3500 || st.Output != 1100 {
		t.Fatalf("totals = in %d / out %d, want 3500 / 1100", st.Input, st.Output)
	}
	if !st.Earliest.Equal(records[0].StartedAt) {
		t.Fatalf("Earliest = %v, want %v", st.Earliest, records[0].StartedAt)
	}
	if !st.Latest.Equal(records[2].StartedAt) {
		t.Fatalf("Latest = %v, want %v", st.Latest, records[2].StartedAt)
	}
}

// 按天表:窗口内按本地自然日分桶,新 → 旧;--days 是整个报表的窗口
// (总览/按天/Top 同一过滤),边界 = 窗口首日零点起算,含今天。
func TestAggregateDailyBucketsAndWindowBoundary(t *testing.T) {
	now := time.Date(2026, 11, 17, 20, 0, 0, 0, fixedTZ)
	inWindow := []SessionStat{
		{ID: "a", StartedAt: time.Date(2026, 11, 17, 9, 0, 0, 0, fixedTZ), Summary: "q1", Input: 300, Output: 100},
		{ID: "b", StartedAt: time.Date(2026, 11, 17, 15, 0, 0, 0, fixedTZ), Summary: "q2", Input: 700, Output: 200},
		{ID: "c", StartedAt: time.Date(2026, 11, 15, 12, 0, 0, 0, fixedTZ), Summary: "q3", Input: 500, Output: 50},
		{ID: "d", StartedAt: time.Date(2026, 11, 11, 0, 0, 30, 0, fixedTZ), Summary: "q4", Input: 100, Output: 10},
	}
	outOfWindow := []SessionStat{
		// 窗口首日(11-11)前一天 23:59 —— 只差一天也必须排除
		{ID: "old", StartedAt: time.Date(2026, 11, 10, 23, 59, 0, 0, fixedTZ), Summary: "old", Input: 99000, Output: 99000},
	}

	st := Aggregate(append(append([]SessionStat{}, inWindow...), outOfWindow...), now, 7)

	if st.Sessions != 4 {
		t.Fatalf("Sessions = %d, want 4 (窗口外会话不进总览)", st.Sessions)
	}
	if st.Input != 1600 || st.Output != 360 {
		t.Fatalf("totals = in %d / out %d, want 1600 / 360", st.Input, st.Output)
	}
	wantDays := []DayStat{
		{Date: time.Date(2026, 11, 17, 0, 0, 0, 0, fixedTZ), Sessions: 2, Input: 1000, Output: 300},
		{Date: time.Date(2026, 11, 15, 0, 0, 0, 0, fixedTZ), Sessions: 1, Input: 500, Output: 50},
		{Date: time.Date(2026, 11, 11, 0, 0, 0, 0, fixedTZ), Sessions: 1, Input: 100, Output: 10},
	}
	if !reflect.DeepEqual(st.Days, wantDays) {
		t.Fatalf("Days = %+v, want %+v", st.Days, wantDays)
	}
}

// Top 5:窗口内按 in+out 降序取前五;同总量时新会话在前,排序必须确定。
func TestAggregateTopFiveByTotalUsage(t *testing.T) {
	now := time.Date(2026, 11, 17, 20, 0, 0, 0, fixedTZ)
	mk := func(id string, day int, in, out int) SessionStat {
		return SessionStat{
			ID:        id,
			StartedAt: time.Date(2026, 11, day, 12, 0, 0, 0, fixedTZ),
			Summary:   "q-" + id,
			Input:     in,
			Output:    out,
		}
	}
	records := []SessionStat{
		mk("tiny", 5, 10, 1),        // 总量最小,进不了 Top 5
		mk("mid2", 8, 200, 20),      // 总量 220
		mk("tie-new", 16, 300, 100), // 总量 400,与 tie-old 同量但更新
		mk("big", 17, 900, 200),     // 总量 1100
		mk("mid1", 6, 500, 150),     // 总量 650
		mk("tie-old", 10, 350, 50),  // 总量 400
	}

	st := Aggregate(records, now, 30)

	if len(st.Top) != 5 {
		t.Fatalf("Top = %d 行, want 5(六取五)", len(st.Top))
	}
	wantOrder := []string{"big", "mid1", "tie-new", "tie-old", "mid2"}
	for i, w := range wantOrder {
		if st.Top[i].ID != w {
			t.Fatalf("Top[%d] = %s, want %s(完整顺序 %v)", i, st.Top[i].ID, w, wantOrder)
		}
	}
	if st.Top[0].Input != 900 || st.Top[0].Output != 200 {
		t.Fatalf("Top[0] usage = %d/%d, want 900/200", st.Top[0].Input, st.Top[0].Output)
	}
}

// 坏文件绝不拖垮统计:损坏文件整文件跳过 + 一条警告;非 .jsonl 文件不扫;
// 目录里只剩坏文件时返回空集而不是错误。
func TestCollectUsageSkipsCorruptFiles(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-x"
	dir := filepath.Join(root, ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// 一场正常会话:in 100 / out 20
	writeUsageSession(t, root, cwd, "正常会话",
		time.Date(2026, 11, 16, 12, 0, 0, 0, fixedTZ), llm.Usage{Input: 100, Output: 20})
	// 一场坏文件:第一行是合法事件,第二行是垃圾 —— 整文件跳过
	corrupt := filepath.Join(dir, "20261115-101010_垃圾会话.jsonl")
	if err := os.WriteFile(corrupt, []byte(
		`{"type":"session_meta","cwd":"/home/river/work/proj-x","started_at":"2026-11-15T10:10:10+08:00"}`+"\n不是 JSON\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 非 .jsonl 文件:不进统计也不报警告
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	recs, warns, err := CollectUsage(root, cwd)
	if err != nil {
		t.Fatalf("坏文件必须跳过而不是报错: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("want 1 record(坏文件与非 .jsonl 都不进), got %d: %+v", len(recs), recs)
	}
	if recs[0].Input != 100 || recs[0].Output != 20 {
		t.Fatalf("好文件 usage = %d/%d, want 100/20", recs[0].Input, recs[0].Output)
	}
	if len(warns) != 1 {
		t.Fatalf("want 1 warning, got %d: %v", len(warns), warns)
	}
	if !strings.Contains(warns[0], "垃圾会话") {
		t.Fatalf("warning 必须点名坏文件, got %q", warns[0])
	}
}
