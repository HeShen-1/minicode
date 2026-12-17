//go:build unix

package runner

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// unlinkRegularFile 使用不带 AT_REMOVEDIR 的 unlinkat 删除普通文件，
// 即使竞态下目标路径被替换为空目录也会由内核返回 EISDIR/EPERM，绝不会误删目录。
func unlinkRegularFile(dir *os.Root, name string) error {
	df, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer df.Close()
	raw, err := df.SyscallConn()
	if err != nil {
		return err
	}
	var unlinkErr error
	if err := raw.Control(func(fd uintptr) {
		for {
			unlinkErr = unix.Unlinkat(int(fd), name, 0)
			if !errors.Is(unlinkErr, syscall.EINTR) {
				return
			}
		}
	}); err != nil {
		return err
	}
	return unlinkErr
}
