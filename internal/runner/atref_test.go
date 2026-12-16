package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceReferencesRangesAndBoundary(t *testing.T) {
	base, outside := t.TempDir(), t.TempDir()
	for path, data := range map[string]string{
		filepath.Join(base, "text.txt"):       "BEFORE\nSELECTED\nAFTER\n",
		filepath.Join(base, "binary.bin"):     "binary\x00not-for-model",
		filepath.Join(base, "large.txt"):      strings.Repeat("x", maxWorkspaceText+1),
		filepath.Join(outside, "private.txt"): "not-for-model",
	} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(outside, "private.txt"), filepath.Join(base, "link.txt")); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"@text.txt:L2", "@text.txt:L2-L2"} {
		got := expandReferences(base, ref)
		if !strings.Contains(got, "SELECTED") || strings.Contains(got, "BEFORE") || strings.Contains(got, "AFTER") {
			t.Fatalf("incorrect line selection %s: %q", ref, got)
		}
	}
	for _, ref := range []string{"@text.txt:L0", "@text.txt:L3-L2", "@text.txt:L999999999999999999999999", "@text.txt:L8", "@missing.txt",
		"@binary.bin", "@large.txt", "@link.txt", "@../shh", "mail@text.txt", "@" + filepath.Join(outside, "private.txt")} {
		if got := expandReferences(base, ref); got != ref {
			t.Errorf("invalid or unsafe reference expanded: %q -> %q", ref, got)
		}
	}
	if got := expandReferences(base, "@text.txt @text.txt"); strings.Count(got, "SELECTED") != 1 || !strings.Contains(got, "AFTER") {
		t.Fatalf("whole-file expansion or dedup failed: %q", got)
	}
}
