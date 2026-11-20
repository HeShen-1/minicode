//go:build linux

// cbreak 终端模式(#24 / #41 / #40):逐键送达才收得到 Shift+Tab / paste /
// Ctrl-C / Ctrl-J。关 ECHO 与 ICANON(回显自己做、字节即到即读);
// #41 关 ISIG——Ctrl-C 作为 0x03 字节进 inputParser 做分级处理。
// #40 关 ICRNL——否则行规程把 Enter 的 CR 翻成 LF,Ctrl-J(0x0a)就与 Enter
// 无法区分;关掉后 Enter=\r(提交)、Ctrl-J=\n(换行),两条路各自直达。
// 非 TTY 不进 cbreak,外部 SIGINT/SIGTERM 与管道语义逐字节不变。OPOST 保留。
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
	raw.Iflag &^= unix.ICRNL // #40:Enter(CR) 与 Ctrl-J(LF) 不再被行规程合并
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG
	raw.Cc[unix.VMIN] = 1  // 有字节即返回,不攒行
	raw.Cc[unix.VTIME] = 0 // 永不超时
	if err := unix.IoctlSetTermios(int(fd), unix.TCSETS, &raw); err != nil {
		return nil
	}
	return func() {
		_ = unix.IoctlSetTermios(int(fd), unix.TCSETS, old)
	}
}
