//go:build unix

package attach

import (
	"context"
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLoadImageFileRejectsFIFOImmediately(t *testing.T) {
	base := t.TempDir()
	fifoPath := filepath.Join(base, "pipe.png")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	start := time.Now()
	res := LoadImageFile(context.Background(), base, "pipe.png", DefaultConfig())
	elapsed := time.Since(start)
	if res.Image != nil || !errors.Is(res.Err, ErrPathInvalid) {
		t.Fatalf("want ErrPathInvalid for FIFO, got %+v err=%v", res, res.Err)
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("FIFO check blocked for %v", elapsed)
	}
}
