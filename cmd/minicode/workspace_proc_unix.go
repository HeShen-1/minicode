//go:build unix

package main

import (
	"os"
	"os/exec"
	"syscall"
)

const probeOpenNonBlock = syscall.O_NONBLOCK

func configureProbeProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProbeProcGroup(p *os.Process) error {
	return syscall.Kill(-p.Pid, syscall.SIGKILL)
}

func shutdownSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}
