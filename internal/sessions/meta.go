package sessions

import (
	"os/exec"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
)

// GitBranch 项目当前 git 分支:cwd 下跑 git rev-parse。
// 非 git 目录 / 无 git 命令 → 空串(元信息缺失不该挡住会话)。
func GitBranch(cwd string) string {
	cmd := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CollectMeta 收集会话元信息(cwd / git 分支 / 启动时间 / profile / model)。
// REPL 启动时调一次,之后每会话固定。
func CollectMeta() Meta {
	cwd := config.BaseDir()
	return Meta{
		Cwd:       cwd,
		GitBranch: GitBranch(cwd),
		StartedAt: time.Now(),
		Profile:   config.Profile(),
		Model:     config.Model(),
	}
}

// GitDirty 工作区脏计数(欢迎卡 #93):added = 未跟踪 + 已暂存新增,
// changed = 其余改动。一次 git status --porcelain,与 GitBranch 同款同步、
// 无超时;非 git 目录 / 出错 → 0, 0(事实缺失只是格子空,不该挡住启动)。
func GitDirty(cwd string) (added, changed int) {
	cmd := exec.Command("git", "status", "--porcelain")
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return 0, 0
	}
	return parsePorcelain(string(out))
}

// parsePorcelain 解析 git status --porcelain 输出(纯函数,便于表驱动测试)。
// 每行前两列是 XY 状态:`??` 未跟踪算 added;X 或 Y 含 A 算已暂存新增;
// 其余(M / D / R / C / T / U …)都算 changed。口径与规格 #92 一致:
// `+` = `??` + `A`,`~` = 其余改动。
func parsePorcelain(out string) (added, changed int) {
	for line := range strings.SplitSeq(out, "\n") {
		if len(line) < 2 {
			continue
		}
		x, y := line[0], line[1]
		if x == '?' && y == '?' {
			added++
			continue
		}
		if x == 'A' || y == 'A' {
			added++
			continue
		}
		changed++
	}
	return added, changed
}
