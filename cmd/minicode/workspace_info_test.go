package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=tester",
		"GIT_AUTHOR_EMAIL=tester@example.invalid",
		"GIT_COMMITTER_NAME=tester",
		"GIT_COMMITTER_EMAIL=tester@example.invalid",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func TestProbeWorkspaceMetaGitCleanDirtyAheadBehindAndToolchains(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	remote := filepath.Join(home, "remote.git")
	repo := filepath.Join(home, "work", "demo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, remote, "init", "--bare")
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "remote", "add", "origin", remote)

	writeUIHostFile(t, filepath.Join(repo, "go.mod"), "module example.com/demo\n\ngo 1.24.0\n")
	writeUIHostFile(t, filepath.Join(repo, "README.md"), "hello\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "init")
	runGit(t, repo, "push", "-u", "origin", "main")

	// 1) 干净工作区 + go.mod 探测 + ~ 路径缩写。
	cleanMeta := probeWorkspaceMeta(context.Background(), repo)
	if cleanMeta.DisplayDir != "~/work/demo" {
		t.Fatalf("DisplayDir = %q, want ~/work/demo", cleanMeta.DisplayDir)
	}
	if cleanMeta.GitBranch != "main" || cleanMeta.GitDirty || cleanMeta.GitAhead != 0 || cleanMeta.GitBehind != 0 {
		t.Fatalf("clean git meta = %+v, want main clean 0/0", cleanMeta)
	}
	if len(cleanMeta.Toolchains) != 1 || cleanMeta.Toolchains[0].Name != "go" || cleanMeta.Toolchains[0].Version == "" {
		t.Fatalf("expected single go toolchain, got %+v", cleanMeta.Toolchains)
	}

	// 2) 本地领先 1 个提交 + 未跟踪改动（脏标记）。
	writeUIHostFile(t, filepath.Join(repo, "README.md"), "hello v2\n")
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "ahead")
	writeUIHostFile(t, filepath.Join(repo, "untracked.txt"), "dirty\n")

	dirtyMeta := probeWorkspaceMeta(context.Background(), repo)
	if dirtyMeta.GitBranch != "main" || !dirtyMeta.GitDirty || dirtyMeta.GitAhead != 1 || dirtyMeta.GitBehind != 0 {
		t.Fatalf("dirty ahead git meta = %+v, want main dirty ahead=1 behind=0", dirtyMeta)
	}

	// 3) 非 Git 空目录不探测未出现特征文件的运行时。
	plainDir := filepath.Join(home, "plain")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plainMeta := probeWorkspaceMeta(context.Background(), plainDir)
	if plainMeta.DisplayDir != "~/plain" || plainMeta.GitBranch != "" || len(plainMeta.Toolchains) != 0 {
		t.Fatalf("plain dir meta = %+v, want ~/plain with empty git/toolchains", plainMeta)
	}
}

func TestParseGitPorcelainV2SanitizesMaliciousBranchAndDetached(t *testing.T) {
	// 恶意分支名含 ANSI CSI、OSC、BiDi 控制符：必须严格净化。
	raw := strings.Join([]string{
		"# branch.oid 1234567890abcdef",
		"# branch.head feat/\x1b[31mred\x1b[0m-\x1b]52;c;ZGF0YQ==\x07\u202ebranch",
		"# branch.ab +3 -2",
		"1 .M N... 100644 100644 100644 abc def main.go",
	}, "\n")
	info := parseGitPorcelainV2(raw)
	if !info.dirty || info.ahead != 3 || info.behind != 2 {
		t.Fatalf("parsed status = %+v, want dirty=true ahead=3 behind=2", info)
	}
	for _, forbidden := range []string{"\x1b", "\x07", "\u202e", "\n"} {
		if strings.Contains(info.branch, forbidden) {
			t.Fatalf("sanitized branch leaked %q: %q", forbidden, info.branch)
		}
	}
	if !strings.Contains(info.branch, "feat/red-") || !strings.Contains(info.branch, "branch") {
		t.Fatalf("unexpected sanitized branch: %q", info.branch)
	}

	// Detached HEAD 退化为 7 位短 SHA。
	detached := "# branch.oid deadbeefcafebabe\n# branch.head (detached)\n"
	dInfo := parseGitPorcelainV2(detached)
	if dInfo.branch != "deadbee" || dInfo.dirty {
		t.Fatalf("detached parse = %+v, want deadbee clean", dInfo)
	}
}

func TestProbeWorkspaceMetaBoundedOnCanceledOrTinyTimeout(t *testing.T) {
	dir := t.TempDir()
	writeUIHostFile(t, filepath.Join(dir, "go.mod"), "module x\n\ngo 1.25.1\n")
	writeUIHostFile(t, filepath.Join(dir, "package.json"), "{}\n")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	meta := probeWorkspaceMeta(ctx, dir)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("canceled probeWorkspaceMeta took too long: %v", elapsed)
	}
	// go version 在已取消上下文下回退读 go.mod 的 go 1.25.1。
	foundGo := false
	for _, tc := range meta.Toolchains {
		if tc.Name == "go" && tc.Version == "1.25.1" {
			foundGo = true
		}
	}
	if !foundGo {
		t.Fatalf("expected go.mod fallback version 1.25.1 when go cmd canceled, got %+v", meta.Toolchains)
	}
}

func TestAbbreviateHomeDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if got := abbreviateHomeDir(home); got != "~" {
		t.Fatalf("home exact = %q, want ~", got)
	}
	if got := abbreviateHomeDir(filepath.Join(home, "a", "b")); got != "~/a/b" {
		t.Fatalf("home subdir = %q, want ~/a/b", got)
	}
	// 仅前缀字符串相似（/home/foo2 vs /home/foo）不得误替换。
	sibling := home + "2/sub"
	if got := abbreviateHomeDir(sibling); strings.HasPrefix(got, "~") {
		t.Fatalf("sibling prefix %q must not abbreviate to ~, got %q", sibling, got)
	}
}
