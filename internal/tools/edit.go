package tools

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/permission"
)

// NewEditFile 构造 edit_file 工具(#20,str_replace 范式,CC 派):
// old_string 与文件内容逐字节精确匹配且唯一命中才替换,小改动不必整文件重写。
//
// 全套防呆,每条错误都是可执行指令(拒绝是输入,不是死刑):
//   - 未读先改 → 拒,指路 read_file(read-before-edit,状态在 ReadTracker)
//   - 多命中   → 拒并列出行号,逼模型带上更多上下文(或显式 replace_all)
//   - not found → 拒,指回 read_file 对照实际内容
//   - old==new / 空 old → 拒,无意义的编辑不污染历史
//
// Action=write:plan 档与 protect_paths 的禁写都在 permission.Decide 生效,
// 本工具不复制权限逻辑;Ask 时人工确认,批准仅本会话(门内管理)。
func NewEditFile(base string, gate *permission.Gate, reads *ReadTracker) Tool {
	base, baseErr := canonicalBase(base)
	return Tool{
		gate:        gate,
		Name:        "edit_file",
		Description: "在工作目录内的一个文本文件里做精确字符串替换(old_string 必须唯一精确命中);没读过的文件先 read_file。",
		Action:      permission.ActionWrite,
		Properties: map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "相对工作目录的路径",
			},
			"old_string": map[string]any{
				"type":        "string",
				"description": "要被替换的原文,必须与文件内容精确匹配且唯一命中",
			},
			"new_string": map[string]any{
				"type":        "string",
				"description": "替换后的新文本(可为空串=删除)",
			},
			"replace_all": map[string]any{
				"type":        "boolean",
				"description": "替换所有命中,默认 false;仅确要批量时显式传 true",
			},
		},
		Required: []string{"path", "old_string", "new_string"},
		Run: func(ctx context.Context, input map[string]any) (string, bool) {
			if baseErr != nil {
				return baseErr.Error(), true
			}
			path, _ := input["path"].(string)
			old, _ := input["old_string"].(string)
			new, _ := input["new_string"].(string)
			replaceAll, _ := input["replace_all"].(bool)
			if path == "" {
				return "错误: 缺少 path 参数", true
			}
			if old == "" {
				return "错误: old_string 为空,拒绝编辑;新建文件用 write_file,先 read_file 确认内容再改", true
			}
			if old == new {
				return "错误: old_string 与 new_string 相同,这次编辑不会有任何变化;明确要改什么再调用", true
			}
			policy := writeTargetPolicy(ctx)
			if err := enforcePolicyPre(base, path, policy, true); err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			target, rel, err := resolveTarget(base, path)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			if !reads.Seen(target) {
				return fmt.Sprintf("错误: 会话未读过该文件,先 read_file %s 再编辑", path), true
			}
			if err := ctx.Err(); err != nil {
				return canceled(err), true
			}
			root, err := os.OpenRoot(base)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			defer root.Close()

			if _, _, err := enforcePolicyOnRoot(root, base, path, rel, policy, true); err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			data, before, err := snapshot(root, rel)
			if err != nil || !reads.matches(target, before) {
				return errReread.Error(), true
			}
			content := string(data)
			n := strings.Count(content, old)
			if n == 0 {
				return fmt.Sprintf("错误: old_string 未找到,先 read_file %s 再对照实际内容重试", path), true
			}
			if n > 1 && !replaceAll {
				return fmt.Sprintf("错误: old_string 命中 %d 处(行号 %s),加上下文重试;确要批量替换用 replace_all: true", n, hitLines(content, old)), true
			}
			count := 1
			if replaceAll {
				count = -1
			}
			updated := strings.Replace(content, old, new, count)
			req := permission.Request{
				Tool: "edit_file", Action: permission.ActionWrite,
				AbsPath: target, RelPath: rel,
				Diff:    diff.Text(content, updated),
				OldText: content, // 原文交给全屏查看器重渲染(#50,评审修复)
				NewText: updated,
			}
			d, reason, answer := gate.CheckV2(ctx, req)
			if err := ctx.Err(); err != nil {
				return canceled(err), true
			}
			if d != permission.Allow {
				if answer.Decision == permission.OutcomeDeny {
					return "用户拒绝编辑该文件。", false
				}
				return fmt.Sprintf("错误: 权限拒绝: %s(如需写入,请让用户调整权限档位或 .minicode.toml [permissions] 规则)", reason), true
			}
			after, err := replaceFile(ctx, root, rel, updated, before)
			if err != nil {
				return fmt.Sprintf("错误: 写入失败: %v", err), true
			}
			reads.record(target, after)
			rootInfo, _ := root.Stat(".")
			notifyWriteObserver(ctx, WriteSnapshot{
				Base:      base,
				RootInfo:  rootInfo,
				RelPath:   rel,
				Existed:   true,
				Mode:      before.Mode(),
				Before:    data,
				After:     []byte(updated),
				AfterMode: after.Mode(),
			})
			return fmt.Sprintf("已编辑 %s:替换 %d 处。", path, n), false
		},
	}
}

// hitLines 列出 old 每次命中的行号(1 起),多命中报错用行号指认位置,
// 模型照着行号回去加上下文即可自纠。
func hitLines(content, old string) string {
	var lines []string
	offset := 0
	for {
		i := strings.Index(content[offset:], old)
		if i < 0 {
			break
		}
		i += offset
		lines = append(lines, strconv.Itoa(1+strings.Count(content[:i], "\n")))
		offset = i + len(old)
	}
	return strings.Join(lines, ", ")
}
