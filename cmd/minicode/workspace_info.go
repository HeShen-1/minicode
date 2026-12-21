package main

import (
	"bufio"
	"context"
	"io"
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
	probeWaitDelay        = 50 * time.Millisecond
	maxProbeOutputBytes   = 64 * 1024
	maxGoModReadBytes     = 16 * 1024
	maxToolchainBadges    = 3
)

// probeWorkspaceMeta 以严格有界预算（250ms）并发探测工作区展示路径、Git 状态与按需运行时版本。
// 任何子进程失败、缺失、超时或指向不可信工作区内二进制均安全跳过，绝不阻塞 TUI 启动；
// 所有外部文本输出经 ui.SanitizeInline 净化。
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

// lookupSafeBinary 解析外部探测工具路径并拒绝位于不可信工作区子树内的任何可执行文件（含符号链接），
// 防止 PATH 包含当前目录或工作区路径时在启动阶段触发工作区内恶意二进制执行（P0-1）。
func lookupSafeBinary(name, workDir string) (string, bool) {
	found, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(found) {
		return "", false
	}
	realBin, err := filepath.EvalSymlinks(found)
	if err != nil || !filepath.IsAbs(realBin) {
		return "", false
	}
	if strings.TrimSpace(workDir) != "" {
		if absWork, err := filepath.Abs(workDir); err == nil {
			if isPathWithinDir(found, absWork) || isPathWithinDir(realBin, absWork) {
				return "", false
			}
			if realWork, err := filepath.EvalSymlinks(absWork); err == nil {
				if isPathWithinDir(found, realWork) || isPathWithinDir(realBin, realWork) {
					return "", false
				}
			}
		}
	}
	return realBin, true
}

func isPathWithinDir(target, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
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
	gitBin, ok := lookupSafeBinary("git", dir)
	if !ok {
		return gitStatusInfo{}
	}
	// 显式关闭 core.fsmonitor / core.untrackedCache / core.hooksPath 与可选锁，
	// 防止在不可信仓库启动探测时执行仓库 .git/config 中的外部命令（P0-1）。
	out := runProbeBinary(ctx, dir, gitBin,
		[]string{"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0"},
		"-c", "core.fsmonitor=false",
		"-c", "core.untrackedCache=false",
		"-c", "core.hooksPath=/dev/null",
		"--no-optional-locks",
		"-C", dir,
		"status", "--porcelain=v2", "--branch",
	)
	if out == "" {
		return gitStatusInfo{}
	}
	return parseGitPorcelainV2(out)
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
	bin, ok := lookupSafeBinary(name, dir)
	if !ok {
		return ""
	}
	return runProbeBinary(ctx, dir, bin, nil, args...)
}

// runProbeBinary 以独立进程组启动探测子进程，超时时向整个进程组发 SIGKILL，
// 配合 WaitDelay 与有界 LimitReader，防止慢孙进程继承 stdout 管道拖垮启动预算（P1-1）。
func runProbeBinary(ctx context.Context, dir, binPath string, extraEnv []string, args ...string) string {
	if ctx.Err() != nil {
		return ""
	}
	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	configureProbeProcGroup(cmd)
	cmd.WaitDelay = probeWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return killProbeProcGroup(cmd.Process)
		}
		return nil
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return ""
	}
	if err := cmd.Start(); err != nil {
		return ""
	}

	var data []byte
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		data, _ = io.ReadAll(io.LimitReader(stdout, maxProbeOutputBytes))
	}()

	select {
	case <-readDone:
	case <-ctx.Done():
		timer := time.NewTimer(probeWaitDelay)
		select {
		case <-readDone:
			timer.Stop()
		case <-timer.C:
			_ = stdout.Close()
			<-readDone
		}
	}

	waitErr := cmd.Wait()
	if ctx.Err() != nil || waitErr != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func probeGoVersion(ctx context.Context, dir string) string {
	if bin, ok := lookupSafeBinary("go", dir); ok {
		// 将 XDG_CONFIG_HOME 指向 os.DevNull，彻底阻止 go version 派生后台 telemetry 子进程写 $HOME/.config/go/telemetry。
		if out := runProbeBinary(ctx, dir, bin, []string{"XDG_CONFIG_HOME=" + os.DevNull, "GOTELEMETRY=off"}, "version"); out != "" {
			if ver := parseGoVersionOutput(out); ver != "" {
				return ver
			}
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

// readGoModVersion 以 O_NONBLOCK 打开并校验常规文件后再有界读取，避免 FIFO/特殊文件阻塞启动（P1-1）。
func readGoModVersion(path string) string {
	f, err := os.OpenFile(path, os.O_RDONLY|probeOpenNonBlock, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	sc := bufio.NewScanner(io.LimitReader(f, maxGoModReadBytes))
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
