//go:build !unix

package runner

import "os"

// unlinkRegularFile 在非 Unix 平台先核验 Lstat 确为普通文件再删除，避免误删目录。
func unlinkRegularFile(dir *os.Root, name string) error {
	info, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return ErrUndoConflict
	}
	return dir.Remove(name)
}
