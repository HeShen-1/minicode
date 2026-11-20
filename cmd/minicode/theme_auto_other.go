//go:build !linux

// theme_auto_other.go — 非 Linux 平台不支持 OSC 11 探测,维持现状(spectrum)。
package main

import (
	"io"
	"os"
	"time"
)

func detectBackgroundLight(_ *os.File, _ io.Writer, _ time.Duration) bool { return false }
