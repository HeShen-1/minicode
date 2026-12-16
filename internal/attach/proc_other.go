//go:build !unix

package attach

import (
	"os"
	"os/exec"
)

const openNonBlockingFlags = 0

func configureProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(p *os.Process) error { return p.Kill() }
