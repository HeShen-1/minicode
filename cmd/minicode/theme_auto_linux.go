//go:build linux

// theme_auto_linux.go — #56:OSC 11 终端背景色探测(亮色 → paperwhite)。
// 还没起读循环(在 go src.run() 之前)时直接读 tty,用 select 限时;
// 探测失败/超时维持现状(spectrum),一个多余字节都不写进 transcript。
package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// detectBackgroundLight 发 OSC 11 查询并解析 rgb;亮背景返回 true。
// timeout 内无完整响应 → false(调用方维持 spectrum)。
func detectBackgroundLight(in *os.File, out io.Writer, timeout time.Duration) bool {
	fmt.Fprint(out, "\x1b]11;?\x1b\\")
	deadline := time.Now().Add(timeout)
	var acc strings.Builder
	buf := make([]byte, 256)
	for time.Now().Before(deadline) {
		if !waitReadableFD(int(in.Fd()), time.Until(deadline)) {
			return false
		}
		n, err := in.Read(buf)
		if err != nil || n == 0 {
			return false
		}
		acc.Write(buf[:n])
		if light, ok := parseOSC11(acc.String()); ok {
			return light
		}
	}
	return false
}

func waitReadableFD(fd int, timeout time.Duration) bool {
	var set unix.FdSet
	set.Bits[fd/64] |= 1 << (uint(fd) % 64)
	tv := unix.NsecToTimeval(int64(timeout))
	n, err := unix.Select(fd+1, &set, nil, nil, &tv)
	return err == nil && n > 0
}

// parseOSC11 从可能分块的响应里抠 rgb:RRRR/GGGG/BBBB 并算亮度。
func parseOSC11(s string) (light, ok bool) {
	i := strings.Index(s, "rgb:")
	if i < 0 {
		return false, false
	}
	tail := s[i+4:]
	if j := strings.IndexAny(tail, "\a\x1b"); j >= 0 {
		tail = tail[:j]
	}
	parts := strings.Split(tail, "/")
	if len(parts) != 3 {
		return false, false
	}
	var sum int64
	for _, p := range parts {
		// 分量 1~4 位十六进制,取**前**两位(高端字节)为 8-bit 语义值:#59
		// 评审修正——按规范缩放的终端发 v*0x0101(50% 灰 = 8080),前后两位等价;
		// 但直接发 16-bit 原值的终端(50% 灰 = 8000)取末两位会误判成全黑,
		// 高端字节才是真正的亮度所在。
		var hex string
		switch len(p) {
		case 1:
			hex = strings.Repeat(p, 2) // "f" → "ff"
		case 2:
			hex = p
		case 4:
			hex = p[:2]
		default:
			return false, false
		}
		v, err := strconv.ParseUint(hex, 16, 8)
		if err != nil {
			return false, false
		}
		sum += int64(v)
	}
	avg := sum / 3
	return avg >= 0x80, true
}
