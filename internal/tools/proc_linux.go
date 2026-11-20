//go:build linux

package tools

import (
	"os/exec"
	"syscall"
)

// hardenProcess Linux 专属加固:父进程死时内核收回子进程(Pdeathsig),
// 防 minicode 崩溃后 sh -c 的孙进程变孤儿继续跑(#48)。
func hardenProcess(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}
