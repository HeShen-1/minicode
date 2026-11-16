package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// NewWriteFile 构造 write_file 工具(整文件覆盖,和 read_file 同一道路径门)。
// 精准 Edit(str_replace)是独立设计票(#8),这里先移植 Python 的覆盖语义。
func NewWriteFile(base string) Tool {
	base, _ = filepath.Abs(base)
	return Tool{
		Name:        "write_file",
		Description: "在工作目录内写入(覆盖)一个文本文件。",
		Properties: map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "相对工作目录的路径",
			},
			"content": map[string]any{
				"type":        "string",
				"description": "要写入的完整文件内容",
			},
		},
		Required: []string{"path", "content"},
		Run: func(_ context.Context, input map[string]any) (string, bool) {
			path, _ := input["path"].(string)
			content, _ := input["content"].(string)
			if path == "" {
				return "错误: 缺少 path 参数", true
			}
			target, err := resolveIn(base, path)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Sprintf("错误: 创建父目录失败: %v", err), true
			}
			if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
				return fmt.Sprintf("错误: 写入失败: %v", err), true
			}
			return fmt.Sprintf("已写入 %s(%d 字符)。注意: 直接覆盖原文件。", path, len(content)), false
		},
	}
}
