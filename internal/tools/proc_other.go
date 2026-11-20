//go:build !linux

package tools

import (
	"os"
	"os/exec"
)

// 非 Linux 平台退化到只杀进程本身(无独立进程组)。
func configureProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(p *os.Process) error { return p.Kill() }
