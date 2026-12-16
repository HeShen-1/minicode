package tools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

var errReread = errors.New("文件已被外部修改，请重新 read_file 后再编辑")

func unchanged(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == b
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Mode() == b.Mode()
}

// 读快照和替换都通过同一根目录句柄，路径检查之后换链也不能跳出工作区。
func snapshot(root *os.Root, rel string) ([]byte, os.FileInfo, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("不是普通文件: %s", rel)
	}
	data, err := io.ReadAll(f)
	return data, info, err
}

func replaceFile(ctx context.Context, root *os.Root, rel, content string, before os.FileInfo) (os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if before == nil {
		if err := root.MkdirAll(filepath.Dir(rel), 0755); err != nil {
			return nil, err
		}
	}
	// 固定父目录，临时文件与目标必在同一目录。失败时只清理临时文件。
	dir, err := root.OpenRoot(filepath.Dir(rel))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	name := filepath.Base(rel)
	tmp := ".minicode-" + rand.Text()
	mode := os.FileMode(0644)
	if before != nil {
		mode = 0600
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return nil, err
	}
	defer dir.Remove(tmp)
	defer f.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := f.WriteString(content); err != nil {
		return nil, err
	}
	if before != nil {
		if err := f.Chmod(before.Mode().Perm()); err != nil {
			return nil, err
		}
	}
	written, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	now, err := dir.Lstat(name)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if !unchanged(before, now) {
		return nil, errReread
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := dir.Rename(tmp, name); err != nil {
		return nil, err
	}
	return written, nil
}
