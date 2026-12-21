//go:build unix

package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

type scanEntryKind uint8

const (
	scanEntryOther scanEntryKind = iota
	scanEntryDir
	scanEntryRegular
	scanEntrySymlink
)

type scanInode struct {
	dev uint64
	ino uint64
}

type pinnedScanDir struct {
	file *os.File
}

// openRootScanDir 从已打开的 os.Root 取得根目录句柄，供后续全程单次 openat 固定目录遍历复用。
func openRootScanDir(root *os.Root) (*pinnedScanDir, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	return &pinnedScanDir{file: f}, nil
}

func (d *pinnedScanDir) Close() error {
	if d == nil || d.file == nil {
		return nil
	}
	return d.file.Close()
}

// statEntry 直接在已固定目录 FD 上执行 fstatat(AT_SYMLINK_NOFOLLOW)，绝不跟随符号链接或按相对路径重开。
func (d *pinnedScanDir) statEntry(name string) (scanEntryKind, scanInode, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(d.file.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	runtime.KeepAlive(d.file)
	if err != nil {
		return scanEntryOther, scanInode{}, err
	}
	ino := scanInode{dev: uint64(st.Dev), ino: uint64(st.Ino)}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return scanEntrySymlink, ino, nil
	case unix.S_IFDIR:
		return scanEntryDir, ino, nil
	case unix.S_IFREG:
		return scanEntryRegular, ino, nil
	default:
		return scanEntryOther, ino, nil
	}
}

// openSubdir 仅执行单次 openat(O_RDONLY|O_DIRECTORY|O_NONBLOCK|O_NOFOLLOW|O_CLOEXEC) 并保留该 FD，
// 在同一句柄上校验 dev/ino 与先前 fstatat 一致，彻底消除二次 OpenRoot 带来的 FIFO 阻塞与 TOCTOU 窗口。
func (d *pinnedScanDir) openSubdir(name string, expected scanInode) (*pinnedScanDir, bool) {
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Openat(int(d.file.Fd()), name, flags, 0)
	runtime.KeepAlive(d.file)
	if err != nil {
		return nil, false
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || (st.Mode&unix.S_IFMT) != unix.S_IFDIR ||
		uint64(st.Dev) != expected.dev || uint64(st.Ino) != expected.ino {
		_ = unix.Close(fd)
		return nil, false
	}
	return &pinnedScanDir{file: os.NewFile(uintptr(fd), name)}, true
}

// readBounded 直接在已保留的目录 FD 上按 64 条分块增量读取，每块检查 ctx 取消与预算上限。
func (d *pinnedScanDir) readBounded(ctx context.Context, budget int) ([]fs.DirEntry, bool, error) {
	if budget <= 0 {
		return nil, true, nil
	}
	var out []fs.DirEntry
	hitCap := false
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		n := min(initScanReadChunk, budget-len(out))
		if n <= 0 {
			hitCap = true
			break
		}
		chunk, err := d.file.ReadDir(n)
		out = append(out, chunk...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, err
		}
		if len(out) >= budget {
			if extra, probeErr := d.file.ReadDir(1); len(extra) > 0 || (probeErr != nil && !errors.Is(probeErr, io.EOF)) {
				hitCap = true
			}
			break
		}
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	return out, hitCap, nil
}
