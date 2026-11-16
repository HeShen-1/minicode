package sessions

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// GitBranch 在 git 仓里返回当前分支;非 git 目录返回空串,不报错。
func TestGitBranchInWorktree(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "t@t"},
		{"config", "user.name", "t"},
		{"commit", "--allow-empty", "-qm", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	cmd := exec.Command("git", "symbolic-ref", "--short", "HEAD")
	cmd.Dir = dir
	want, err := cmd.Output()
	if err != nil {
		t.Skip("detached or unavailable")
	}
	if got := GitBranch(dir); got != strings.TrimSpace(string(want)) {
		t.Fatalf("GitBranch = %q, want %q", got, strings.TrimSpace(string(want)))
	}
}

func TestGitBranchOutsideRepoIsEmpty(t *testing.T) {
	dir := t.TempDir()
	if got := GitBranch(dir); got != "" {
		t.Fatalf("non-git dir must give empty branch, got %q", got)
	}
}

// CollectMeta 的各列与 config 对齐(cwd 采 BaseDir 的语义)。
func TestCollectMetaFillsAllColumns(t *testing.T) {
	t.Setenv("MINI_AGENT_DIR", "")
	t.Setenv("MINI_AGENT_PROFILE", "bold")
	t.Setenv("MINI_AGENT_MODEL", "glm-5.3-flash[1m]")
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	meta := CollectMeta()
	if meta.Cwd != wd {
		t.Fatalf("meta.Cwd = %q, want %q", meta.Cwd, wd)
	}
	if meta.Profile != "bold" || meta.Model != "glm-5.3-flash" {
		t.Fatalf("profile/model not collected: %q %q", meta.Profile, meta.Model)
	}
	if meta.StartedAt.IsZero() {
		t.Fatal("started_at missing")
	}
	if filepath.IsAbs(meta.Cwd) == false {
		t.Fatalf("cwd should be absolute: %q", meta.Cwd)
	}
}
