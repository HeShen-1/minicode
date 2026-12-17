//go:build unix

package mcp

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// configureProcGroup 将 MCP 子进程放入独立进程组，确保关闭时可一并清理所有后代进程。
func configureProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminateProcGroup(p *os.Process) error {
	return syscall.Kill(-p.Pid, syscall.SIGTERM)
}

func killProcGroup(p *os.Process) error {
	return syscall.Kill(-p.Pid, syscall.SIGKILL)
}

// waitProcGroupGrace 与 stderr EOF 解耦：在 cmd.Wait() 回收 leader 前，
// 按真实进程组存活状态（kill(-pid, 0) == ESRCH）轮询等待宽限期结束。
func waitProcGroupGrace(p *os.Process, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if errors.Is(syscall.Kill(-p.Pid, 0), syscall.ESRCH) {
			return false
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return true
		}
		time.Sleep(min(15*time.Millisecond, remaining))
	}
}
