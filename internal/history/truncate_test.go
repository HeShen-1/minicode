package history

import (
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/config"
)

func TestTruncateSmallPassesThrough(t *testing.T) {
	small := "一行\n两行\n"
	if got := Truncate(small); got != small {
		t.Fatalf("small text should pass through, got %q", got)
	}
}

func TestTruncateCutsAndMarks(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < config.MaxToolLines+20; i++ {
		sb.WriteString("x\n")
	}
	got := Truncate(sb.String())
	if !strings.Contains(got, "已截断") {
		t.Fatalf("want truncation marker, got tail %q", got[len(got)-60:])
	}
	if n := strings.Count(got, "\n"); n > config.MaxToolLines+2 {
		t.Fatalf("truncated text still too long: %d newlines", n)
	}
}
