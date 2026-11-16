//go:build linux

// cbreak 终端模式(#24):Shift+Tab 与 bracketed paste 只有在「逐键送达」的
// 输入模式下才收得到。只关 ECHO 与 ICANON(回显自己做、字节即到即读),
// 特意保留 ISIG(Ctrl-C 仍发 SIGINT,REPL 既有信号语义不动)与 OPOST
// (输出侧换行翻译不受影响)。不引 TUI 框架,termios 两步 ioctl 够用。
package main

import "golang.org/x/sys/unix"

// enableCbreak 把 fd 所在终端切到 cbreak;成功返回还原函数,失败(非终端/
// ioctl 不支持)返回 nil,调用方退回逐行 Scanner 路径。
func enableCbreak(fd uintptr) func() {
	old, err := unix.IoctlGetTermios(int(fd), unix.TCGETS)
	if err != nil {
		return nil // 非 TTY:探测即判定
	}
	raw := *old
	raw.Lflag &^= unix.ECHO | unix.ICANON
	raw.Cc[unix.VMIN] = 1  // 有字节即返回,不攒行
	raw.Cc[unix.VTIME] = 0 // 永不超时
	if err := unix.IoctlSetTermios(int(fd), unix.TCSETS, &raw); err != nil {
		return nil
	}
	return func() {
		_ = unix.IoctlSetTermios(int(fd), unix.TCSETS, old)
	}
}
