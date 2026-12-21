//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestUIHostInitScanAndOpenPinnedSubdirNonBlockingOnFIFO 回归 P2-1：
// 1) 工作区包含 FIFO 命名管道时，scanWorkspaceForInit 立即跳过且不阻塞；
// 2) 若目录在 Lstat 后被替换成 FIFO，openPinnedSubdir 以 O_DIRECTORY|O_NONBLOCK|O_NOFOLLOW 探测立即返回 false 不阻塞。
func TestUIHostInitScanAndOpenPinnedSubdirNonBlockingOnFIFO(t *testing.T) {
	base := t.TempDir()
	mustWriteInitTestFile(t, filepath.Join(base, "go.mod"), "module example.com/fifo\n")
	if err := os.Mkdir(filepath.Join(base, "realdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	fifoPath := filepath.Join(base, "pipe.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo failed: %v", err)
	}

	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// 1) 扫描包含 FIFO 的工作区必须迅速完成且不包含 pipe.fifo。
	done := make(chan struct{})
	var inv initWorkspaceInventory
	var scanErr error
	go func() {
		defer close(done)
		inv, scanErr = scanWorkspaceForInit(context.Background(), root)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("scanWorkspaceForInit blocked on FIFO")
	}
	if scanErr != nil {
		t.Fatalf("scanWorkspaceForInit failed: %v", scanErr)
	}
	for _, entry := range inv.entries {
		if strings.Contains(entry, "pipe.fifo") {
			t.Fatalf("FIFO should be excluded from scan entries: %v", inv.entries)
		}
	}

	// 2) 模拟 fstatat 看到目录后被调包成 FIFO 或符号链接：openSubdir 单次 openat 非阻塞返回 false，绝不阻塞。
	rootDir, err := openRootScanDir(root)
	if err != nil {
		t.Fatal(err)
	}
	defer rootDir.Close()
	kind, dirIno, err := rootDir.statEntry("realdir")
	if err != nil || kind != scanEntryDir {
		t.Fatalf("statEntry(realdir) = (%v, %+v, %v)", kind, dirIno, err)
	}
	probeDone := make(chan bool, 1)
	go func() {
		sub, ok := rootDir.openSubdir("pipe.fifo", dirIno)
		if sub != nil {
			_ = sub.Close()
		}
		probeDone <- ok
	}()
	select {
	case ok := <-probeDone:
		if ok {
			t.Fatal("openSubdir unexpectedly succeeded on FIFO")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("openSubdir blocked on FIFO swap")
	}

	// 正向对照：真实目录返回有效且可读的固定子目录句柄。
	sub, ok := rootDir.openSubdir("realdir", dirIno)
	if !ok || sub == nil {
		t.Fatal("openSubdir failed on legitimate directory")
	}
	_ = sub.Close()
}
