//go:build !linux

// reader_gate_other.go — 非 Linux 退化闸(评审 P1):直接透传 Read,
// 行为与旧版一致;Linux 之外暂无 cbreak 支持(见 cbreak_other.go),
// 外部编辑器路径也不在这些平台上出现。
package main

import "os"

type readerGate struct{}

func newReaderGate() *readerGate { return &readerGate{} }

func (g *readerGate) suspend() {}
func (g *readerGate) resume()  {}

func (g *readerGate) read(tty *os.File, buf []byte) (int, error) {
	return tty.Read(buf)
}
