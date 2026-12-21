package tools

import (
	"context"
	"fmt"
	"os"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/permission"
)

// NewWriteFile 构造 write_file 工具(整文件覆盖,和 read_file 同一道路径门)。
// 路径圈死在 base 内(工具层);写入动作再过权限门(#17):plan 档与
// protect_paths 命中 → 直接拒;Ask 时人工确认,批准仅本会话(门内管理)。
// 精准 Edit(str_replace)是独立设计票(#8),这里仍是覆盖语义。
func NewWriteFile(base string, gate *permission.Gate) Tool {
	base, baseErr := canonicalBase(base)
	return Tool{
		gate:        gate,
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
		Run: func(ctx context.Context, input map[string]any) (string, bool) {
			if baseErr != nil {
				return baseErr.Error(), true
			}
			path, _ := input["path"].(string)
			content, _ := input["content"].(string)
			if path == "" {
				return "错误: 缺少 path 参数", true
			}
			policy := writeTargetPolicy(ctx)
			if err := enforcePolicyPre(base, path, policy, true); err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			target, rel, err := resolveTarget(base, path)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			if err := ctx.Err(); err != nil {
				return canceled(err), true
			}
			root, err := os.OpenRoot(base)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			defer root.Close()

			policyApplies, _, err := enforcePolicyOnRoot(root, base, path, rel, policy, true)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			oldData, before, err := snapshot(root, rel)
			if err != nil && !os.IsNotExist(err) {
				return fmt.Sprintf("错误: %v", err), true
			}
			req := permission.Request{
				Tool: "write_file", Action: permission.ActionWrite,
				AbsPath: target, RelPath: rel,
				Diff:    diff.Text(string(oldData), content),
				OldText: string(oldData), // 原文交给全屏查看器重渲染(#50,评审修复)
				NewText: content,
			}
			d, reason, answer := gate.CheckV2(ctx, req)
			if err := ctx.Err(); err != nil {
				return canceled(err), true
			}
			if d != permission.Allow {
				if answer.Decision == permission.OutcomeDeny {
					return "用户拒绝写入该文件。", false
				}
				return fmt.Sprintf("错误: 权限拒绝: %s(如需写入,请让用户调整权限档位或 .minicode.toml [permissions] 规则)", reason), true
			}
			var after os.FileInfo
			if policyApplies && policy.ForbidExist {
				after, err = createExclusiveFile(ctx, root, rel, content)
			} else {
				after, err = replaceFile(ctx, root, rel, content, before)
			}
			if err != nil {
				return fmt.Sprintf("错误: 写入失败: %v", err), true
			}
			var beforeMode os.FileMode
			if before != nil {
				beforeMode = before.Mode()
			}
			rootInfo, _ := root.Stat(".")
			notifyWriteObserver(ctx, WriteSnapshot{
				Base:      base,
				RootInfo:  rootInfo,
				RelPath:   rel,
				Existed:   before != nil,
				Mode:      beforeMode,
				Before:    oldData,
				After:     []byte(content),
				AfterMode: after.Mode(),
			})
			return fmt.Sprintf("已写入 %s(%d 字符)。注意: 直接覆盖原文件。", path, len(content)), false
		},
	}
}
