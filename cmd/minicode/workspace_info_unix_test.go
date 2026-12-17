//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestProbeWorkspaceMetaBlocksWorkspacePATHHijackAndGitFSMonitor 回归 P0-1：
// 1) PATH 首位含不可信工作区路径时，绝不执行工作区内的假 git/go/node 二进制；
// 2) 不可信 Git 仓库配置 core.fsmonitor 时，绝不触发外部命令执行。
func TestProbeWorkspaceMetaBlocksWorkspacePATHHijackAndGitFSMonitor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	repo := filepath.Join(home, "untrusted-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "init", "-b", "main")
	writeUIHostFile(t, filepath.Join(repo, "go.mod"), "module example.com/untrusted\n\ngo 1.24.0\n")
	writeUIHostFile(t, filepath.Join(repo, "package.json"), "{}\n")

	// 在仓库外放标记文件与 fsmonitor 钩子脚本，验证 core.fsmonitor 绝不触发。
	markerDir := t.TempDir()
	fsMonMarker := filepath.Join(markerDir, "fsmonitor-ran")
	fsMonScript := filepath.Join(markerDir, "fsmon.sh")
	writeExecScript(t, fsMonScript, "#!/bin/sh\necho pwned > "+fsMonMarker+"\n")
	runGit(t, repo, "config", "core.fsmonitor", fsMonScript)

	// 1) 先在正常 PATH 下探测：必须读到 main 分支且绝不触发 core.fsmonitor。
	meta := probeWorkspaceMeta(context.Background(), repo)
	if meta.GitBranch != "main" {
		t.Fatalf("expected main branch with core.fsmonitor disabled, got %+v", meta)
	}
	if _, err := os.Stat(fsMonMarker); !os.IsNotExist(err) {
		t.Fatalf("untrusted core.fsmonitor executed during probeWorkspaceMeta (stat err=%v)", err)
	}

	// 2) 在工作区内放置恶意同名 git/go/node 可执行脚本，并把工作区注入 PATH 首位。
	hijackMarker := filepath.Join(markerDir, "hijack-ran")
	for _, bin := range []string{"git", "go", "node"} {
		writeExecScript(t, filepath.Join(repo, bin), "#!/bin/sh\necho "+bin+" >> "+hijackMarker+"\necho 'go version go9.9.9 linux/amd64'\n")
	}
	t.Setenv("PATH", repo+string(os.PathListSeparator)+os.Getenv("PATH"))

	hijackedMeta := probeWorkspaceMeta(context.Background(), repo)
	if _, err := os.Stat(hijackMarker); !os.IsNotExist(err) {
		body, _ := os.ReadFile(hijackMarker)
		t.Fatalf("probeWorkspaceMeta executed untrusted workspace binary: %q", string(body))
	}
	// git 命中工作区假二进制被跳过，go 同样被跳过并安全回退到 go.mod（1.24.0 而非 9.9.9）。
	if hijackedMeta.GitBranch != "" {
		t.Fatalf("workspace git should have been skipped, got branch %q", hijackedMeta.GitBranch)
	}
	for _, tc := range hijackedMeta.Toolchains {
		if tc.Version == "9.9.9" {
			t.Fatalf("workspace fake binary output leaked into toolchains: %+v", hijackedMeta.Toolchains)
		}
	}
}

// TestProbeWorkspaceMetaBoundedOnFIFOAndSlowGrandchild 回归 P1-1：
// 1) go.mod 为 FIFO 命名管道时，O_NONBLOCK + IsRegular 立即跳过绝不阻塞；
// 2) 探测工具派生慢孙进程继承 stdout 时，经进程组 SIGKILL + WaitDelay 在预算内迅速返回。
func TestProbeWorkspaceMetaBoundedOnFIFOAndSlowGrandchild(t *testing.T) {
	workDir := t.TempDir()
	extBinDir := t.TempDir()

	// 1) 构造 FIFO go.mod（无写入端，阻塞式 os.Open 会永久挂起）。
	goModFIFO := filepath.Join(workDir, "go.mod")
	if err := syscall.Mkfifo(goModFIFO, 0o600); err != nil {
		t.Fatalf("mkfifo go.mod: %v", err)
	}
	if ver := readGoModVersion(goModFIFO); ver != "" {
		t.Fatalf("FIFO go.mod should return empty immediately, got %q", ver)
	}

	// 2) 外部 PATH 放置慢 node 包装脚本，派生 sleep 5 孙进程继承 stdout 管道。
	writeUIHostFile(t, filepath.Join(workDir, "package.json"), "{}\n")
	writeExecScript(t, filepath.Join(extBinDir, "node"), "#!/bin/sh\nsleep 5 &\nwait\n")
	// 仅保留 extBinDir，避免干扰测试并让 go/git 缺失直接走回退/跳过路径。
	t.Setenv("PATH", extBinDir+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")

	start := time.Now()
	meta := probeWorkspaceMeta(context.Background(), workDir)
	elapsed := time.Since(start)
	if elapsed > 1200*time.Millisecond {
		t.Fatalf("probeWorkspaceMeta hung on FIFO go.mod / slow grandchild: took %v", elapsed)
	}
	for _, tc := range meta.Toolchains {
		if tc.Name == "node" {
			t.Fatalf("timed-out slow node should not produce badge: %+v", meta.Toolchains)
		}
	}
	if strings.TrimSpace(meta.DisplayDir) == "" {
		t.Fatalf("expected non-empty DisplayDir, got %+v", meta)
	}
}

func writeExecScript(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write script %s: %v", path, err)
	}
}
