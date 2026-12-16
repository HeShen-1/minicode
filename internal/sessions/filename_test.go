package sessions

import (
	"testing"
	"time"
)

var ts = time.Date(2026, 11, 16, 15, 30, 45, 0, time.FixedZone("CST", 8*3600))

func TestFileNameOmitsQuestion(t *testing.T) {
	for _, question := range []string{"private prompt", "怎么解析 JSON 文件?", "///"} {
		if got := FileName(ts, question); got != "20261116-153045_session.jsonl" {
			t.Fatalf("unexpected session file name %q", got)
		}
	}
}

func TestProjectSlugUsesFullPath(t *testing.T) {
	got := ProjectSlug("/home/river/work/Python/minicode")
	if got != "home-river-work-python-minicode" {
		t.Fatalf("slug should lowercase the full path, got %q", got)
	}
}

func TestProjectSlugCollapsesSeparators(t *testing.T) {
	if got := ProjectSlug("/tmp//my  proj/"); got != "tmp-my-proj" {
		t.Fatalf("repeated separators should collapse to one dash, got %q", got)
	}
	if got := ProjectSlug("/"); got != "unknown" {
		t.Fatalf("empty slug should fall back to 'unknown', got %q", got)
	}
}
