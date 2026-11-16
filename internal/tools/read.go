package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HeShen-1/mini-agent/internal/history"
	"github.com/HeShen-1/mini-agent/internal/permission"
)

// NewReadFile 构造 read_file 工具,读写圈死在 base 目录内。
// 路径圈死:resolve 符号链接后必须仍落在 base 里——../、绝对路径、
// 指向圈外的符号链接全部拒绝(能力可枚举 → 空间白名单,stage-1 笔记)。
// 读动作过权限门保持统一(#17:读默认全开,门只做登记,不拦读)。
func NewReadFile(base string, gate *permission.Gate) Tool {
	base, _ = filepath.Abs(base)
	return Tool{
		Name:        "read_file",
		Description: "读取工作目录内的一个文本文件,返回其内容(过长会截断)。",
		Action:      permission.ActionRead,
		Properties: map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "相对工作目录的路径,如 'sample.txt'",
			},
		},
		Required: []string{"path"},
		Run: func(_ context.Context, input map[string]any) (string, bool) {
			path, _ := input["path"].(string)
			if path == "" {
				return "错误: 缺少 path 参数", true
			}
			target, err := resolveIn(base, path)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			rel, err := filepath.Rel(base, target)
			if err != nil {
				rel = path
			}
			d, reason := gate.Check(permission.Request{
				Tool: "read_file", Action: permission.ActionRead,
				AbsPath: target, RelPath: rel,
			})
			if d == permission.Deny {
				return fmt.Sprintf("错误: 权限拒绝: %s", reason), true
			}
			data, err := os.ReadFile(target)
			if err != nil {
				return fmt.Sprintf("错误: 文件不存在或不可读: %s", path), true
			}
			return history.Truncate(string(data)), false
		},
	}
}

// resolveIn 把 path 解析进 base 圈内;越界返回错误。
func resolveIn(base, path string) (string, error) {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(base, path)
	}
	// EvalSymlinks 跟随符号链接后再判界,防"圈内链接指向圈外";
	// 目标不存在时保留原路径,交给上层的"文件不存在"分支。
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	rel, err := filepath.Rel(base, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("路径越界,只允许读取 %s 内的文件", base)
	}
	return abs, nil
}
