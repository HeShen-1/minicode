package tools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var errReread = errors.New("文件已被外部修改，请重新 read_file 后再编辑")

// WriteSnapshot 携带 write_file/edit_file 原子替换成功瞬间的精确前后快照，
// 供上层 runner 直接构造检查点，消除工具返回后再重读磁盘的 TOCTOU 竞态。
type WriteSnapshot struct {
	Base      string
	RootInfo  os.FileInfo
	RelPath   string
	Existed   bool
	Mode      os.FileMode
	Before    []byte
	After     []byte
	AfterMode os.FileMode
}

// WriteObserver 在 write_file/edit_file 原子替换成功后同步接收精确前后快照。
type WriteObserver func(WriteSnapshot)

type writeObserverKey struct{}

// WithWriteObserver 在 ctx 上挂载文件写快照观察者。
func WithWriteObserver(ctx context.Context, fn WriteObserver) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, writeObserverKey{}, fn)
}

func notifyWriteObserver(ctx context.Context, snap WriteSnapshot) {
	if fn, ok := ctx.Value(writeObserverKey{}).(WriteObserver); ok && fn != nil {
		fn(snap)
	}
}

// WriteTargetPolicy 在工具真实落盘边界强制目标路径前置条件（禁符号链接、仅新建 O_EXCL）。
type WriteTargetPolicy struct {
	RelPath       string
	ForbidExist   bool
	ForbidSymlink bool
}

type writePolicyKey struct{}

// WithWriteTargetPolicy 在 ctx 上挂载特定相对路径的写入前置约束。
func WithWriteTargetPolicy(ctx context.Context, p *WriteTargetPolicy) context.Context {
	if p == nil || strings.TrimSpace(p.RelPath) == "" {
		return ctx
	}
	cp := *p
	cp.RelPath = filepath.ToSlash(filepath.Clean(strings.TrimSpace(cp.RelPath)))
	return context.WithValue(ctx, writePolicyKey{}, &cp)
}

func writeTargetPolicy(ctx context.Context) *WriteTargetPolicy {
	if p, ok := ctx.Value(writePolicyKey{}).(*WriteTargetPolicy); ok && p != nil {
		return p
	}
	return nil
}

func cleanRawRelForPolicy(base, rawPath string) (string, bool) {
	cleaned := filepath.Clean(rawPath)
	if filepath.IsAbs(cleaned) {
		rel, err := filepath.Rel(base, cleaned)
		if err != nil {
			return "", false
		}
		return filepath.ToSlash(filepath.Clean(rel)), true
	}
	return filepath.ToSlash(cleaned), true
}

func matchesRawWritePolicy(base, rawPath string, p *WriteTargetPolicy) bool {
	if p == nil || p.RelPath == "" {
		return false
	}
	rawRel, ok := cleanRawRelForPolicy(base, rawPath)
	return ok && rawRel == p.RelPath
}

// enforcePolicyPre 在 resolveTarget 解引用符号链接之前校验原始路径，
// 阻止指向工作区内其他文件的符号链接（如 AGENTS.md -> important.go / secret.txt）被悄悄解引用读取或覆盖。
func enforcePolicyPre(base, rawPath string, p *WriteTargetPolicy, checkForbidExist bool) error {
	if !matchesRawWritePolicy(base, rawPath, p) {
		return nil
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	_, err = checkPolicyLstat(root, p, checkForbidExist)
	return err
}

// enforcePolicyOnRoot 在 resolveTarget 解析后同时校验双向路径一致性：
// 只要 raw 或 resolved 任一侧命中受保护目标，ForbidSymlink 下即要求两侧严格一致且 Lstat 为普通文件。
func enforcePolicyOnRoot(root *os.Root, base, rawPath, resolvedRel string, p *WriteTargetPolicy, checkForbidExist bool) (bool, os.FileInfo, error) {
	if p == nil || p.RelPath == "" {
		return false, nil, nil
	}
	cleanRaw, hasRaw := cleanRawRelForPolicy(base, rawPath)
	cleanResolved := filepath.ToSlash(filepath.Clean(resolvedRel))
	rawMatch := hasRaw && cleanRaw == p.RelPath
	resMatch := cleanResolved == p.RelPath
	if !rawMatch && !resMatch {
		return false, nil, nil
	}
	if p.ForbidSymlink && (!hasRaw || cleanRaw != cleanResolved) {
		return true, nil, fmt.Errorf("目标路径 %s 与解析结果 %s 不一致（涉及符号链接），拒绝访问受保护目标 %s", rawPath, cleanResolved, p.RelPath)
	}
	info, err := checkPolicyLstat(root, p, checkForbidExist)
	return true, info, err
}

func checkPolicyLstat(root *os.Root, p *WriteTargetPolicy, checkForbidExist bool) (os.FileInfo, error) {
	info, err := root.Lstat(p.RelPath)
	switch {
	case err == nil:
		if p.ForbidSymlink && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("目标路径 %s 不是普通文件（符号链接或目录），拒绝访问", p.RelPath)
		}
		if checkForbidExist && p.ForbidExist {
			return nil, fmt.Errorf("目标文件 %s 已存在（仅允许新建），拒绝覆盖", p.RelPath)
		}
		return info, nil
	case os.IsNotExist(err):
		return nil, nil
	default:
		return nil, fmt.Errorf("检查目标路径 %s 失败: %w", p.RelPath, err)
	}
}

// createExclusiveFile 使用内核原子 O_CREATE|O_EXCL 创建新文件，消除检查与写入之间的 TOCTOU 覆写窗口。
func createExclusiveFile(ctx context.Context, root *os.Root, rel, content string) (os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := root.MkdirAll(filepath.Dir(rel), 0755); err != nil {
		return nil, err
	}
	dir, err := root.OpenRoot(filepath.Dir(rel))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	name := filepath.Base(rel)
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		if os.IsExist(err) {
			return nil, fmt.Errorf("目标文件 %s 已存在（仅允许新建），拒绝覆盖", filepath.ToSlash(filepath.Clean(rel)))
		}
		return nil, err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = dir.Remove(name)
		return nil, err
	}
	written, err := f.Stat()
	if err != nil {
		_ = f.Close()
		_ = dir.Remove(name)
		return nil, err
	}
	if err := f.Close(); err != nil {
		_ = dir.Remove(name)
		return nil, err
	}
	return written, nil
}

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
