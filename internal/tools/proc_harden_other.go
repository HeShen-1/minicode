//go:build !linux

package tools

import "os/exec"

// hardenProcess 非 Linux 无 Pdeathsig 对应物,退化 no-op。
func hardenProcess(cmd *exec.Cmd) {}
