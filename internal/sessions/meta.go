package sessions

import (
	"os/exec"
	"strings"
	"time"

	"github.com/HeShen-1/mini-agent/internal/config"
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
