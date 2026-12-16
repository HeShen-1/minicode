package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
)

func TestAuditedSessionCoexistsWithLegacyAndReplays(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	message := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "private first question"}}}
	legacy := writeLegacyAuditFixture(t, root, cwd, "legacy")
	rec := New(root)
	rec.OpenAudited(Meta{Cwd: cwd, StartedAt: ts.AddDate(0, 0, 1), Model: "test"})
	pos := AuditPosition{SessionID: auditID(rec.Path()), UserTurn: 1, ModelTurn: 1, Attempt: 1}
	rec.Message(message)
	rec.RequestAudit(RequestAuditEvent{AuditPosition: pos, RedactedEndpoint: "https://user:pass@example.test/api-secret?key=secret", Model: "test"})
	rec.CompactionAudit(CompactionAuditEvent{AuditPosition: pos, TriggerReason: "test"})
	rec.ToolAudit(ToolAuditEvent{AuditPosition: pos, CallID: "c", PersistErr: "write failed"})
	rec.UsageAudit(UsageAuditEvent{AuditPosition: pos, CallKind: UsageRetry, Cost: UsageCost{Status: CostUnknown}})
	rec.Close()
	if !strings.HasPrefix(filepath.Base(filepath.Dir(rec.Path())), "project-") || strings.Contains(rec.Path(), "private") {
		t.Fatalf("session path unexpectedly exposes user content: %q", rec.Path())
	}
	path, err := FindAuditSession(root, cwd, "")
	if err != nil || path != rec.Path() {
		t.Fatalf("latest=%s, %v", path, err)
	}
	for _, id := range []string{pos.SessionID, legacy} {
		row, err := ResolvePath(root, cwd, id)
		if err != nil || row == "" {
			t.Fatalf("could not resolve %q: %v", id, err)
		}
	}
	rows, err := List(root, cwd)
	if err != nil || len(rows) != 2 || rows[0].ID != pos.SessionID || rows[1].ID != legacy {
		t.Fatalf("list omitted a storage format: %v %v", rows, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	report, err := ReadAudit(f, pos.SessionID, 1)
	if err != nil || len(report.Requests) != 1 || len(report.Compactions) != 1 || len(report.Tools) != 1 || len(report.Usage) != 1 ||
		report.Requests[0].RedactedEndpoint != "https://example.test" || report.Tools[0].PersistErr != "write failed" {
		t.Fatalf("audit round trip: %+v %v", report, err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	messages, err := Replay(f)
	if err != nil || !reflect.DeepEqual(messages, []llm.Message{message}) {
		t.Fatalf("audit changed legacy replay semantics: %+v %v", messages, err)
	}
}

func TestInspectRejectsCollidingLegacyDirectory(t *testing.T) {
	root, parent := t.TempDir(), t.TempDir()
	cwd := filepath.Join(parent, "proj.case")
	other := filepath.Join(parent, "proj-case")
	if ProjectSlug(cwd) != ProjectSlug(other) {
		t.Fatal("test requires colliding legacy slugs")
	}
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	id := writeLegacyAuditFixture(t, root, other, "another-project")
	if _, err := FindAuditSession(root, cwd, id); err == nil {
		t.Fatal("inspect exposed a colliding project's session")
	}
}

func TestFindAuditSessionFromSymlinkedWorkspace(t *testing.T) {
	root := t.TempDir()
	physical, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "workspace-link")
	if err := os.Symlink(physical, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	legacy := writeLegacyAuditFixture(t, root, alias, "legacy-via-symlink")
	rec := New(root)
	rec.OpenAudited(Meta{Cwd: physical, StartedAt: ts.AddDate(0, 0, 1), Model: "test"})
	rec.Close()
	for _, tc := range []struct{ id, want string }{
		{"", rec.Path()},
		{auditID(rec.Path()), rec.Path()},
		{legacy, filepath.Join(root, ProjectSlug(alias), legacy+".jsonl")},
	} {
		path, err := FindAuditSession(root, alias, tc.id)
		if err != nil || path != tc.want {
			t.Errorf("FindAuditSession(%q, %q) = %q, %v; want %q", alias, tc.id, path, err, tc.want)
		}
	}
}

func writeLegacyAuditFixture(t *testing.T, root, cwd, name string) string {
	t.Helper()
	dir := filepath.Join(root, ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := json.NewEncoder(f).Encode(event{Type: "session_meta", Cwd: cwd, StartedAt: &ts}); err != nil {
		t.Fatal(err)
	}
	return name
}
