//go:build unix

package attach

import (
	"os"
	"os/exec"
	"syscall"
)

const openNonBlockingFlags = syscall.O_NONBLOCK

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(p *os.Process) error {
	return syscall.Kill(-p.Pid, syscall.SIGKILL)
}
