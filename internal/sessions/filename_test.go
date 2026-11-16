package sessions

import (
	"strings"
	"testing"
	"time"
)

var ts = time.Date(2026, 11, 16, 15, 30, 45, 0, time.FixedZone("CST", 8*3600))

func TestFileNameTimestampPlusSummary(t *testing.T) {
	got := FileName(ts, "怎么解析 JSON 文件?")
	if !strings.HasPrefix(got, "20261116-153045_") {
		t.Fatalf("filename must start with timestamp, got %q", got)
	}
	if !strings.HasSuffix(got, ".jsonl") {
		t.Fatalf("filename must end with .jsonl, got %q", got)
	}
	if strings.ContainsAny(got, "/:*?\"<>| ") {
		t.Fatalf("filename must be filesystem-safe, got %q", got)
	}
	if !strings.Contains(got, "怎么解析-JSON-文件") {
		t.Fatalf("summary should keep CJK/alnum and dash-separate the rest, got %q", got)
	}
}

func TestFileNameCapsSummaryAt30Runes(t *testing.T) {
	long := strings.Repeat("汉", 40)
	got := FileName(ts, long)
	summary := strings.TrimSuffix(strings.TrimPrefix(got, "20261116-153045_"), ".jsonl")
	if n := len([]rune(summary)); n != 30 {
		t.Fatalf("summary must be capped at 30 runes, got %d (%q)", n, summary)
	}
}

func TestFileNameEmptyQuestion(t *testing.T) {
	got := FileName(ts, "///")
	if got != "20261116-153045_session.jsonl" {
		t.Fatalf("unsanitizable question should fall back to 'session', got %q", got)
	}
}

func TestProjectSlugUsesFullPath(t *testing.T) {
	got := ProjectSlug("/home/river/work/Python/mini-agent")
	if got != "home-river-work-python-mini-agent" {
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
