package sessions

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
)

func TestProjectDirectoriesAndLegacyDiscovery(t *testing.T) {
	root, base := t.TempDir(), t.TempDir()
	for _, pair := range [][2]string{{"a/b-c", "a-b/c"}, {"生产", "测试"}, {"A/worktree", "a/worktree"}} {
		t.Run(pair[0], func(t *testing.T) {
			cwd, other := filepath.Join(base, pair[0]), filepath.Join(base, pair[1])
			for _, path := range []string{cwd, other} {
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			started := time.Now()
			rec, foreign := New(root), New(root)
			rec.Open(Meta{Cwd: cwd, StartedAt: started}, "private_prompt")
			foreign.OpenAudited(Meta{Cwd: other, StartedAt: started.Add(time.Second)})
			rec.Close()
			foreign.Close()
			if filepath.Dir(rec.Path()) == filepath.Dir(foreign.Path()) || strings.Contains(rec.Path(), "private_prompt") {
				t.Fatalf("wrong project isolation: %q and %q", rec.Path(), foreign.Path())
			}
			localID := writeLegacyAuditFixture(t, root, cwd, "legacy-local")
			foreignID := writeLegacyAuditFixture(t, root, other, "legacy-foreign")
			rows, err := List(root, cwd)
			if err != nil || len(rows) != 2 || rows[0].ID != auditID(rec.Path()) || rows[1].ID != localID {
				t.Fatalf("unexpected list: %+v, %v", rows, err)
			}
			if got := Latest(root, cwd); got != rows[0].ID {
				t.Fatalf("latest session ID = %q", got)
			}
			for _, lookup := range []func(string, string, string) (string, error){ResolvePath, FindAuditSession} {
				if got, err := lookup(root, cwd, localID); err != nil || filepath.Base(got) != localID+".jsonl" {
					t.Fatalf("legacy session unavailable: %q, %v", got, err)
				}
				if _, err := lookup(root, cwd, foreignID); err == nil {
					t.Fatal("foreign session was accepted")
				}
			}
			if _, err := Resume(root, cwd, foreignID); err == nil {
				t.Fatal("resumed foreign session")
			}
		})
	}
}

func TestAttachmentSidecarRoundTripAndRecovery(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	rec := New(root)
	rec.Open(Meta{Cwd: cwd, StartedAt: ts}, "screenshots")
	images := []llm.Block{{Type: llm.BlockText, Text: "Please compare these screenshots."}}
	for _, marker := range []byte{7, 8, 9} {
		raw := bytes.Repeat([]byte{marker}, 5<<20)
		images = append(images, llm.Block{Type: llm.BlockImage, Image: &llm.ImageData{
			MIME: "image/png", Base64: base64.StdEncoding.EncodeToString(raw), Width: 800, Height: 600, Name: "screen.png",
		}})
	}
	msg := llm.Message{Role: "user", Blocks: images}
	rawBytes := len(images[1].Image.Base64) * 3
	if rawBytes <= 16<<20 {
		t.Fatalf("fixture must exceed the old line limit, got %d", rawBytes)
	}
	rec.Message(msg)
	rec.Restore([]llm.Message{msg}, 1, 0, 0, 0, 0)
	if _, err := rec.Fork(); err != nil {
		t.Fatal(err)
	}
	rec.Close()
	path := rec.Path()
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 4096 || !bytes.Contains(data, []byte(`"sha256"`)) {
		t.Fatalf("JSONL should hold compact refs, got %d bytes, %v", len(data), err)
	}
	parent := filepath.Dir(path)
	sidecars := filepath.Join(parent, "attachments")
	for _, dir := range []string{parent, sidecars} {
		info, err := os.Stat(dir)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("session directory %s should be private: %v, %v", dir, info, err)
		}
	}
	files, err := os.ReadDir(sidecars)
	if err != nil || len(files) != 3 {
		t.Fatalf("restore and fork should reuse three sidecars: %v, %v", files, err)
	}
	for _, f := range files {
		info, err := f.Info()
		if err != nil || info.Size() != 5<<20 || info.Mode().Perm() != 0o600 {
			t.Fatalf("invalid sidecar: %v, %v", info, err)
		}
	}
	replayed := replayFile(t, path)
	if !reflect.DeepEqual(replayed.Messages, []llm.Message{msg}) || len(replayed.Warnings) != 0 {
		t.Fatalf("attachment round trip failed (%d messages): %v", len(replayed.Messages), replayed.Warnings)
	}

	if err := os.Remove(filepath.Join(sidecars, files[0].Name())); err != nil {
		t.Fatal(err)
	}
	state := replayFile(t, path)
	if len(state.Warnings) == 0 || !strings.Contains(state.Warnings[0], files[0].Name()) {
		t.Fatalf("missing attachment diagnostic: %v", state.Warnings)
	}
	var imgs, missing int
	for _, b := range state.Messages[0].Blocks {
		if b.Image != nil {
			imgs++
		}
		if b.Type == llm.BlockText && strings.Contains(b.Text, "attachment unavailable") {
			missing++
		}
	}
	if imgs != 2 || missing != 1 {
		t.Fatalf("expected two available images and one placeholder, got %d and %d", imgs, missing)
	}
}

func replayFile(t *testing.T, path string) ReplayState {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	state, err := ReplayWithDiagnostics(f)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestResumeRecoveredTailKeepsNextTurnReplayable(t *testing.T) {
	for _, tail := range []string{`{"type":"message","message":`, "malformed JSON\n"} {
		root, cwd := t.TempDir(), t.TempDir()
		rec := New(root)
		rec.Open(Meta{Cwd: cwd, StartedAt: ts}, "")
		question := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "persisted"}}}
		rec.Message(question)
		rec.Checkpoint(1, 1, 0, 0, 0, 0)
		rec.Message(llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockToolCall, Name: "run_command", ID: "unfinished"}}})
		rec.Close()
		f, err := os.OpenFile(rec.Path(), os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(tail); err != nil {
			t.Fatal(err)
		}
		f.Close()
		resumed := New(root)
		state, err := resumed.ResumeAdopted(cwd, "latest")
		if err != nil || !reflect.DeepEqual(state.Messages, []llm.Message{question}) ||
			len(state.Warnings) != 1 || !strings.Contains(state.Warnings[0], "corrupt trailing") {
			t.Fatalf("resume failed to recover tail: %+v, %v", state, err)
		}
		next := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "continued"}}}
		resumed.Message(next)
		resumed.Close()
		again := replayFile(t, rec.Path())
		if !reflect.DeepEqual(again.Messages, []llm.Message{question, next}) {
			t.Fatalf("continued history is not replayable: %+v", again)
		}
	}
}

func TestReplayLegacyInlineImage(t *testing.T) {
	stream := `{"type":"message","message":{"role":"user","blocks":[{"type":"image","image":{"mime":"image/png","base64":"YWJj","width":4,"height":3,"name":"old.png"}}]}}`
	state, err := ReplayWithDiagnostics(strings.NewReader(stream))
	want := llm.ImageData{MIME: "image/png", Base64: "YWJj", Width: 4, Height: 3, Name: "old.png"}
	if err != nil || len(state.Messages) != 1 || len(state.Warnings) != 0 ||
		state.Messages[0].Blocks[0].Image == nil || *state.Messages[0].Blocks[0].Image != want {
		t.Fatalf("legacy inline image failed to replay: %+v, %v", state, err)
	}
}

func TestResumeAdoptedRejectsConcurrentAppend(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	first, second := New(root), New(root)
	defer second.Close()
	first.OpenAudited(Meta{Cwd: cwd, StartedAt: ts})
	defer first.Close()
	if _, err := second.ResumeAdopted(cwd, "latest"); err == nil || second.Path() != "" {
		t.Fatalf("two recorders adopted the same active session: %v", err)
	}
	first.Close()
	if _, err := second.ResumeAdopted(cwd, "latest"); err != nil || second.Path() != first.Path() {
		t.Fatalf("closed session should be available again: %v", err)
	}
}

func TestForkLegacySessionUsesHashedDirectoryAndOpaqueID(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	id := writeLegacyAuditFixture(t, root, cwd, "20261116-153045_private-prompt")
	rec := New(root)
	defer rec.Close()
	if _, err := rec.ResumeAdopted(cwd, id); err != nil {
		t.Fatal(err)
	}
	legacy := rec.Path()
	msg := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockImage,
		Image: &llm.ImageData{MIME: "image/png", Base64: "YWJj"}}}}
	rec.Message(msg)
	forked, err := rec.Fork()
	if err != nil || strings.Contains(forked, "private-prompt") || filepath.Dir(rec.Path()) != filepath.Join(root, projectDir(cwd)) {
		t.Fatalf("fork of legacy session %q wrote to %q: %v", id, rec.Path(), err)
	}
	for _, path := range []string{legacy, rec.Path()} {
		state := replayFile(t, path)
		if !reflect.DeepEqual(state.Messages, []llm.Message{msg}) || len(state.Warnings) > 0 {
			t.Fatalf("fork lost an attachment: %+v", state)
		}
	}
}
