//go:build !unix

package tools

import (
	"os"
	"os/exec"
)

// 非 unix 平台退化到只杀进程本身(无独立进程组原语)。
func configureProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(p *os.Process) error { return p.Kill() }
