package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/ui"
)

const (
	workspaceProbeTimeout = 250 * time.Millisecond
	maxToolchainBadges    = 3
)

// probeWorkspaceMeta 以严格有界预算（250ms）并发探测工作区展示路径、Git 状态与按需运行时版本。
// 任何子进程失败、缺失或超时均静默降级跳过，绝不阻塞 TUI 启动；所有外部文本输出经 ui.SanitizeInline 净化。
func probeWorkspaceMeta(ctx context.Context, dir string) ui.WorkspaceMeta {
	if ctx == nil {
		ctx = context.Background()
	}
	meta := ui.WorkspaceMeta{
		DisplayDir: abbreviateHomeDir(dir),
	}
	if strings.TrimSpace(dir) == "" {
		return meta
	}

	probeCtx, cancel := context.WithTimeout(ctx, workspaceProbeTimeout)
	defer cancel()

	type probeSpec struct {
		name string
		fn   func(context.Context, string) string
	}
	var specs []probeSpec
	if fileExists(filepath.Join(dir, "go.mod")) {
		specs = append(specs, probeSpec{name: "go", fn: probeGoVersion})
	}
	if fileExists(filepath.Join(dir, "package.json")) {
		specs = append(specs, probeSpec{name: "node", fn: probeNodeVersion})
	}
	if fileExists(filepath.Join(dir, "Cargo.toml")) {
		specs = append(specs, probeSpec{name: "rust", fn: probeRustVersion})
	}
	if fileExists(filepath.Join(dir, "pyproject.toml")) || fileExists(filepath.Join(dir, "requirements.txt")) {
		specs = append(specs, probeSpec{name: "py", fn: probePythonVersion})
	}
	if len(specs) > maxToolchainBadges {
		specs = specs[:maxToolchainBadges]
	}

	var (
		wg      sync.WaitGroup
		gitInfo gitStatusInfo
		results = make([]ui.ToolchainBadge, len(specs))
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		gitInfo = probeGitStatus(probeCtx, dir)
	}()

	for i, spec := range specs {
		wg.Add(1)
		go func(idx int, sp probeSpec) {
			defer wg.Done()
			if ver := strings.TrimSpace(ui.SanitizeInline(sp.fn(probeCtx, dir))); ver != "" {
				results[idx] = ui.ToolchainBadge{Name: sp.name, Version: ver}
			}
		}(i, spec)
	}
	wg.Wait()

	meta.GitBranch = gitInfo.branch
	meta.GitDirty = gitInfo.dirty
	meta.GitAhead = gitInfo.ahead
	meta.GitBehind = gitInfo.behind
	for _, tc := range results {
		if tc.Name != "" && tc.Version != "" {
			meta.Toolchains = append(meta.Toolchains, tc)
		}
	}
	return meta
}

func abbreviateHomeDir(dir string) string {
	clean := strings.TrimSpace(ui.SanitizeInline(dir))
	if clean == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return clean
	}
	cleanDir := filepath.Clean(clean)
	cleanHome := filepath.Clean(home)
	if cleanDir == cleanHome {
		return "~"
	}
	prefix := cleanHome + string(filepath.Separator)
	if strings.HasPrefix(cleanDir, prefix) {
		rel := strings.TrimPrefix(cleanDir, prefix)
		return "~/" + filepath.ToSlash(rel)
	}
	return clean
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

type gitStatusInfo struct {
	branch string
	dirty  bool
	ahead  int
	behind int
}

func probeGitStatus(ctx context.Context, dir string) gitStatusInfo {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain=v2", "--branch")
	// 禁用可选索引锁与交互提示，防止在只读或大仓库中阻塞启动探测。
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return gitStatusInfo{}
	}
	return parseGitPorcelainV2(string(out))
}

func parseGitPorcelainV2(raw string) gitStatusInfo {
	var info gitStatusInfo
	var oid string
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# ") {
			switch {
			case strings.HasPrefix(line, "# branch.head "):
				info.branch = strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
			case strings.HasPrefix(line, "# branch.oid "):
				oid = strings.TrimSpace(strings.TrimPrefix(line, "# branch.oid "))
			case strings.HasPrefix(line, "# branch.ab "):
				fields := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
				for _, f := range fields {
					if strings.HasPrefix(f, "+") {
						if n, err := strconv.Atoi(strings.TrimPrefix(f, "+")); err == nil && n > 0 {
							info.ahead = n
						}
					} else if strings.HasPrefix(f, "-") {
						if n, err := strconv.Atoi(strings.TrimPrefix(f, "-")); err == nil && n > 0 {
							info.behind = n
						}
					}
				}
			}
			continue
		}
		// 任意非注释状态行（1/2/u/?）即表明工作区存在暂存、未暂存或未跟踪改动。
		info.dirty = true
	}
	if info.branch == "(detached)" {
		if oid != "" && oid != "(initial)" {
			if len(oid) > 7 {
				oid = oid[:7]
			}
			info.branch = oid
		} else {
			info.branch = "detached"
		}
	}
	info.branch = strings.TrimSpace(ui.SanitizeInline(info.branch))
	return info
}

func runProbeCommand(ctx context.Context, dir, name string, args ...string) string {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func probeGoVersion(ctx context.Context, dir string) string {
	if out := runProbeCommand(ctx, dir, "go", "version"); out != "" {
		if ver := parseGoVersionOutput(out); ver != "" {
			return ver
		}
	}
	return readGoModVersion(filepath.Join(dir, "go.mod"))
}

func parseGoVersionOutput(out string) string {
	for _, field := range strings.Fields(out) {
		if strings.HasPrefix(field, "go") && len(field) > 2 && field[2] >= '0' && field[2] <= '9' {
			return strings.TrimPrefix(field, "go")
		}
	}
	return ""
}

func readGoModVersion(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for i := 0; i < 64 && sc.Scan(); i++ {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == "go" {
			return strings.TrimSpace(fields[1])
		}
	}
	return ""
}

func probeNodeVersion(ctx context.Context, dir string) string {
	out := runProbeCommand(ctx, dir, "node", "-v")
	if out == "" {
		return ""
	}
	return strings.Fields(out)[0]
}

func probeRustVersion(ctx context.Context, dir string) string {
	out := runProbeCommand(ctx, dir, "rustc", "--version")
	fields := strings.Fields(out)
	if len(fields) >= 2 && fields[0] == "rustc" {
		return fields[1]
	}
	return ""
}

func probePythonVersion(ctx context.Context, dir string) string {
	out := runProbeCommand(ctx, dir, "python3", "--version")
	fields := strings.Fields(out)
	if len(fields) >= 2 && strings.EqualFold(fields[0], "python") {
		return fields[1]
	}
	return ""
}
