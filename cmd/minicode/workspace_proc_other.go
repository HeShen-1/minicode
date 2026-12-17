//go:build !unix

package main

import (
	"os"
	"os/exec"
)

const probeOpenNonBlock = 0

func configureProbeProcGroup(cmd *exec.Cmd) {}

func killProbeProcGroup(p *os.Process) error {
	return p.Kill()
}
