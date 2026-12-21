//go:build !unix

package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
)

type scanEntryKind uint8

const (
	scanEntryOther scanEntryKind = iota
	scanEntryDir
	scanEntryRegular
	scanEntrySymlink
)

type scanInode struct {
	info os.FileInfo
}

type pinnedScanDir struct {
	root  *os.Root
	owned bool
}

func openRootScanDir(root *os.Root) (*pinnedScanDir, error) {
	return &pinnedScanDir{root: root, owned: false}, nil
}

func (d *pinnedScanDir) Close() error {
	if d == nil || !d.owned || d.root == nil {
		return nil
	}
	return d.root.Close()
}

func (d *pinnedScanDir) statEntry(name string) (scanEntryKind, scanInode, error) {
	info, err := d.root.Lstat(name)
	if err != nil {
		return scanEntryOther, scanInode{}, err
	}
	ino := scanInode{info: info}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return scanEntrySymlink, ino, nil
	case info.IsDir():
		return scanEntryDir, ino, nil
	case info.Mode().IsRegular():
		return scanEntryRegular, ino, nil
	default:
		return scanEntryOther, ino, nil
	}
}

func (d *pinnedScanDir) openSubdir(name string, expected scanInode) (*pinnedScanDir, bool) {
	sub, err := d.root.OpenRoot(name)
	if err != nil {
		return nil, false
	}
	stat, err := sub.Stat(".")
	if err != nil || !stat.IsDir() || (expected.info != nil && !os.SameFile(expected.info, stat)) {
		_ = sub.Close()
		return nil, false
	}
	return &pinnedScanDir{root: sub, owned: true}, true
}

func (d *pinnedScanDir) readBounded(ctx context.Context, budget int) ([]fs.DirEntry, bool, error) {
	if budget <= 0 {
		return nil, true, nil
	}
	f, err := d.root.Open(".")
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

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
		chunk, err := f.ReadDir(n)
		out = append(out, chunk...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, err
		}
		if len(out) >= budget {
			if extra, probeErr := f.ReadDir(1); len(extra) > 0 || (probeErr != nil && !errors.Is(probeErr, io.EOF)) {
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
