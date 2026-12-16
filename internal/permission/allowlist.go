package permission

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// 每个规范目录一个文件。进程内串行读改写，原子替换，撤销后下一次判定重新读盘。
var listMu sync.Mutex

type allowlist struct{ dir, path string }

func workspaceList(workspace, dir string) (allowlist, error) {
	if workspace == "" {
		return allowlist{}, errors.New("未指定工作区")
	}
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return allowlist{}, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return allowlist{}, err
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return allowlist{}, err
		}
		dir = filepath.Join(home, ".config", "minicode", "allowlists")
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return allowlist{}, err
	}
	return allowlist{dir, filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(abs))))}, nil
}

func (l allowlist) read() ([]string, error) {
	for _, p := range []string{l.dir, l.path} {
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if info.Mode().Perm()&0077 != 0 || (p == l.dir && !info.IsDir()) || (p == l.path && !info.Mode().IsRegular()) {
			return nil, errors.New("白名单类型或权限不安全")
		}
	}
	data, err := os.ReadFile(l.path)
	if err != nil {
		return nil, err
	}
	var rules []string
	if err = json.Unmarshal(data, &rules); err != nil {
		return nil, err
	}
	return rules, nil
}

func (l allowlist) update(rule string, remove bool) error {
	listMu.Lock()
	defer listMu.Unlock()
	if err := os.MkdirAll(l.dir, 0700); err != nil {
		return err
	}
	rules, err := l.read()
	if err != nil {
		return err
	}
	i := slices.Index(rules, rule)
	if remove {
		if i < 0 {
			return errors.New("白名单规则不存在")
		}
		rules = slices.DeleteFunc(rules, func(s string) bool { return s == rule })
	} else {
		if i >= 0 {
			return nil
		}
		rules = append(rules, rule)
	}
	data, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(l.dir, ".allow-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), l.path)
}

// ListAllowlist 返回可供撤销的完整规则；可选参数为测试用白名单目录。
func ListAllowlist(workspace string, dir ...string) ([]string, error) {
	l, err := workspaceList(workspace, firstDir(dir))
	if err != nil {
		return nil, err
	}
	return l.read()
}

func RevokeAllowlistRule(workspace, rule string, dir ...string) error {
	l, err := workspaceList(workspace, firstDir(dir))
	if err != nil {
		return err
	}
	return l.update(rule, true)
}

func firstDir(dir []string) string {
	if len(dir) > 0 {
		return dir[0]
	}
	return ""
}
