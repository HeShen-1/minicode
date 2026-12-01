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

// 欢迎卡 git 口径(#92 / #93):`+` = `??` + `A`,`~` = 其余改动。
func TestParsePorcelain(t *testing.T) {
	cases := []struct {
		name           string
		out            string
		added, changed int
	}{
		{"untracked", "?? new.txt\n", 1, 0},
		{"staged add", "A  added.txt\n", 1, 0},
		{"staged then modified", "AM both.txt\n", 1, 0},
		{"unstaged modify", " M mod.txt\n", 0, 1},
		{"staged+unstaged modify", "MM mm.txt\n", 0, 1},
		{"deleted", "D  gone.txt\n", 0, 1},
		{"renamed", "R  old -> new\n", 0, 1},
		{"conflict", "UU clash.txt\n", 0, 1},
		{"empty", "", 0, 0},
		{"garbage", "garbage\n", 0, 1},
		{"mixed", "?? a\nA  b\n M c\nMM d\nD  e\nR  f -> g\nUU h\n", 2, 5},
		{"no trailing newline", "?? a\nA  b\n M c", 2, 1},
	}
	for _, c := range cases {
		a, ch := parsePorcelain(c.out)
		if a != c.added || ch != c.changed {
			t.Errorf("%s: parsePorcelain = (%d, %d), want (%d, %d)", c.name, a, ch, c.added, c.changed)
		}
	}
}

// 真实 git 仓库冒烟:一次未跟踪 + 一次已暂存新增 + 一次未暂存修改 → (2, 1)。
func TestGitDirtySmoke(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+filepath.Join(dir, "gitcfg"), "GIT_CONFIG_SYSTEM=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "t@t")
	git("config", "user.name", "t")
	for name, body := range map[string]string{"base.txt": "base\n", "mod.txt": "v1\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("commit", "-q", "-m", "base")
	for name, body := range map[string]string{"staged.txt": "new\n", "untracked.txt": "new\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "staged.txt")
	if err := os.WriteFile(filepath.Join(dir, "mod.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, ch := GitDirty(dir)
	if a != 2 || ch != 1 {
		t.Fatalf("GitDirty = (%d, %d), want (2, 1)", a, ch)
	}
	if a, ch := GitDirty(t.TempDir()); a != 0 || ch != 0 {
		t.Fatalf("非 git 目录 = (0, 0), got (%d, %d)", a, ch)
	}
}
