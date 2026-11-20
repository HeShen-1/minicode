//go:build linux

// reader_gate_linux.go — 读循环的「让位闸」(评审 P1)。#45 Ctrl-G 与
// #43 v 都要 spawn $EDITOR 独占终端,而读循环阻塞在 read() 里时会抢走
// 编辑器的每一个键(内核把字节发给等待队列里最早的 reader)。
// 方案:read 前先 select(tty | 唤醒管道);挂起期间只等管道、不碰 tty,
// 字节留在内核输入队列给子进程;resume 写管道把循环叫回来。
package main

import (
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

type readerGate struct {
	mu   sync.Mutex
	stop bool
	w    *os.File // 管道写端(发唤醒字节)
	r    *os.File // 管道读端(fd 进 select)
}

func newReaderGate() *readerGate {
	r, w, err := os.Pipe()
	if err != nil {
		return nil // 拿不到管道就退化为无闸(行为同旧版),不挡主流程
	}
	return &readerGate{w: w, r: r}
}

// suspend 请求让位:阻塞在 select 的循环被唤醒字节叫起后进入只等管道态。
func (g *readerGate) suspend() {
	g.mu.Lock()
	g.stop = true
	g.mu.Unlock()
	g.wake()
}

// resume 收回读权。
func (g *readerGate) resume() {
	g.mu.Lock()
	g.stop = false
	g.mu.Unlock()
	g.wake()
}

func (g *readerGate) wake() { _, _ = g.w.Write([]byte{0}) }

// read 阻塞读 tty;挂起期间让位(字节留给子进程),resume 后继续。
func (g *readerGate) read(tty *os.File, buf []byte) (int, error) {
	tfd := int(tty.Fd())
	wfd := int(g.r.Fd())
	for {
		g.mu.Lock()
		stop := g.stop
		g.mu.Unlock()
		if stop {
			if err := waitReadable(wfd); err != nil {
				return 0, err
			}
			drainFD(wfd)
			continue
		}
		ttyReady, wakeReady, err := selectReadable(tfd, wfd)
		if err != nil {
			return 0, err
		}
		if wakeReady {
			drainFD(wfd)
			// 唤醒优先复核挂起:即使 tty 同时就绪也不读——
			// 那枚字节属于刚接管的子进程,不吃进来。
			continue
		}
		if !ttyReady {
			continue // 无限超时下二选一必有就绪;防御
		}
		return unix.Read(tfd, buf)
	}
}

// selectReadable 无限等待两个 fd 任一可读。
func selectReadable(a, b int) (bool, bool, error) {
	var rfds unix.FdSet
	rfds.Set(a)
	rfds.Set(b)
	max := a
	if b > max {
		max = b
	}
	if _, err := unix.Select(max+1, &rfds, nil, nil, nil); err != nil {
		if err == unix.EINTR {
			return false, false, nil // 信号打断:重试由调用方循环兜住
		}
		return false, false, err
	}
	return rfds.IsSet(a), rfds.IsSet(b), nil
}

// waitReadable 无限等待单个 fd 可读(挂起态只等唤醒管道)。
func waitReadable(fd int) error {
	var rfds unix.FdSet
	rfds.Set(fd)
	for {
		if _, err := unix.Select(fd+1, &rfds, nil, nil, nil); err != nil {
			if err == unix.EINTR {
				continue
			}
			return err
		}
		return nil
	}
}

// drainFD 取走一枚唤醒字节就返回。写端每次只写 1 字节;多出的字节只会
// 造成一次多余的 stop 复核,无碍。绝不能循环读到空——os.Pipe 的读端
// 在部分平台是阻塞 fd,读到空会永远挂住(实测复现)。
func drainFD(fd int) {
	var b [1]byte
	_, _ = unix.Read(fd, b[:])
}
