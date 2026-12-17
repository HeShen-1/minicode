//go:build !unix

package mcp

import (
	"os"
	"os/exec"
	"time"
)

func configureProcGroup(*exec.Cmd) {}

func terminateProcGroup(p *os.Process) error {
	return p.Kill()
}

func killProcGroup(p *os.Process) error {
	return p.Kill()
}

func waitProcGroupGrace(_ *os.Process, timeout time.Duration) bool {
	time.Sleep(timeout)
	return true
}
