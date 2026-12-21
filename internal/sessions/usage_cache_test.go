package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 旧 JSONL 的 turn_end.usage 没有 cache 字段:重放应正常读、缓存计数为 0;
// 新字段出现时按列求和,且不改变 Input/Output 的求和口径(#39)。
func TestCollectUsageCacheFieldsBackwardCompatible(t *testing.T) {
	root, cwd := t.TempDir(), "/home/river/work/proj-cache"
	dir := filepath.Join(root, ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 11, 20, 10, 0, 0, 0, fixedTZ).Format(time.RFC3339)
	old := `{"type":"session_meta","ts":"` + ts + `","cwd":"` + cwd + `","started_at":"` + ts + `","model":"m"}
{"type":"turn_end","ts":"` + ts + `","turn":1,"usage":{"input":100,"output":10}}
`
	fresh := `{"type":"session_meta","ts":"` + ts + `","cwd":"` + cwd + `","started_at":"` + ts + `","model":"m"}
{"type":"turn_end","ts":"` + ts + `","turn":1,"usage":{"input":1000,"output":20,"cache_read":800,"cache_creation":100}}
`
	for name, body := range map[string]string{"old.jsonl": old, "fresh.jsonl": fresh} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	recs, warns, err := CollectUsage(root, cwd)
	if err != nil || len(warns) != 0 {
		t.Fatalf("CollectUsage: err=%v warns=%v", err, warns)
	}
	if len(recs) != 2 {
		t.Fatalf("want 2 records, got %d", len(recs))
	}
	var oldRec, freshRec *SessionStat
	for i := range recs {
		switch {
		case strings.HasPrefix(recs[i].ID, "old"):
			oldRec = &recs[i]
		case strings.HasPrefix(recs[i].ID, "fresh"):
			freshRec = &recs[i]
		}
	}
	if oldRec == nil || freshRec == nil {
		t.Fatalf("两条记录都要解析出来: %+v", recs)
	}
	if oldRec.Input != 100 || oldRec.CacheRead != 0 || oldRec.CacheCreation != 0 {
		t.Fatalf("旧 JSONL 应正常读且缓存为 0: %+v", oldRec)
	}
	if freshRec.Input != 1000 || freshRec.CacheRead != 800 || freshRec.CacheCreation != 100 {
		t.Fatalf("新字段应按列求和: %+v", freshRec)
	}
	now := time.Date(2026, 11, 21, 10, 0, 0, 0, fixedTZ)
	st := Aggregate(recs, now, 30)
	if st.CacheRead != 800 || st.CacheCreation != 100 {
		t.Fatalf("聚合应带缓存列: %+v", st)
	}
}
