package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/permission"
)

// NewWriteFile 构造 write_file 工具(整文件覆盖,和 read_file 同一道路径门)。
// 路径圈死在 base 内(工具层);写入动作再过权限门(#17):plan 档与
// protect_paths 命中 → 直接拒;Ask 时人工确认,批准仅本会话(门内管理)。
// 精准 Edit(str_replace)是独立设计票(#8),这里仍是覆盖语义。
func NewWriteFile(base string, gate *permission.Gate) Tool {
	base, _ = filepath.Abs(base)
	return Tool{
		Name:        "write_file",
		Description: "在工作目录内写入(覆盖)一个文本文件。",
		Action:      permission.ActionWrite,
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
			rel, err := filepath.Rel(base, target)
			if err != nil {
				rel = path
			}
			// 权限模态要展示变更预览(v3):旧内容读不到按空文件算(新建),
			// diff 只服务展示,绝不让读取失败影响写入本身。
			oldData, _ := os.ReadFile(target)
			req := permission.Request{
				Tool: "write_file", Action: permission.ActionWrite,
				AbsPath: target, RelPath: rel,
				Diff:     diff.Text(string(oldData), content),
				OldText:  string(oldData), // 原文交给全屏查看器重渲染(#50,评审修复)
				NewText:  content,
			}
			d, reason := gate.Check(req)
			switch d {
			case permission.Deny:
				return fmt.Sprintf("错误: 权限拒绝: %s(如需写入,请让用户调整权限档位或 .minicode.toml [permissions] 规则)", reason), true
			case permission.Ask:
				if !gate.Prompt(req, reason) {
					return "用户拒绝写入该文件。", false
				}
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
