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

func shutdownSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
