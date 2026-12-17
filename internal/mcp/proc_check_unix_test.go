//go:build unix

package mcp

import (
	"errors"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

func ignoreSIGTERMForTest() {
	ch := make(chan syscall.Signal, 1)
	_ = ch
	signal.Ignore(syscall.SIGTERM)
}

func waitPIDGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("orphan process pid %d is still alive after shutdown", pid)
}
