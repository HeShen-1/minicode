//go:build unix

package runner

import (
	"errors"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

func ignoreRunnerSIGTERMForTest() {
	signal.Ignore(syscall.SIGTERM)
}

func waitRunnerPIDGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("orphan process pid %d is still alive after Engine.Close()", pid)
}

func sendSIGTERMForTest(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}

const isUnixTest = true
