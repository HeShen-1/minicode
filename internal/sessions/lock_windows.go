package sessions

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockSession(f *os.File) error {
	// Windows 字节锁会阻止其他句柄读取；锁定日志永远不会到达的偏移。
	offset := windows.Overlapped{OffsetHigh: 1 << 30}
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset)
}
