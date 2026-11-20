//go:build linux

package tools

import (
	"os"
	"os/exec"
	"syscall"
)

// configureProcessGroup 把命令放进独立进程组(#48):sh -c "sleep 5" 这类
// 命令被杀时,孙进程不能留在原组里继续占着 stdout 管道让 cmd.Wait 卡死。
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup 杀整组(#48),负 pid = 进程组。
func killProcessGroup(p *os.Process) error {
	return syscall.Kill(-p.Pid, syscall.SIGKILL)
}
