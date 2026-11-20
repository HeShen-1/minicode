//go:build unix

package tools

import (
	"os"
	"os/exec"
	"syscall"
)

// configureProcessGroup 把命令放进独立进程组(#48):sh -c "sleep 5" 这类
// 命令被杀时,孙进程不能留在原组里继续占着 stdout 管道让 cmd.Wait 卡死。
// Setpgid 与 kill(-pgid) 在整个 unix 家族可用(评审修复:此前只在 Linux 开,
// macOS 开发机上 Esc 打断只杀 sh 本身,<done> 可能等到孙进程 EOF 才返回)。
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup 杀整组(#48),负 pid = 进程组。
func killProcessGroup(p *os.Process) error {
	return syscall.Kill(-p.Pid, syscall.SIGKILL)
}
