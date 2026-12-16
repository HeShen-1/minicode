package tools

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/HeShen-1/minicode/internal/permission"
)

// globMaxResults 单次返回的文件数上限(#21,CC 同款 100):
// mtime 排序保证最新文件排前,触顶截断提示收窄 pattern,列表不淹没上下文。
const globMaxResults = 100

// NewGlob 构造 glob 工具(只读,Action=read,所有权限档自动放行):
// 在 base 圈内递归匹配 pattern,输出一条路径一行(相对 base,可直接喂给 read_file)。
// 语义跟 ripgrep --files -g 对齐:复用 permission.GlobMatch,** 吞任意层、
// 无斜杠模式按基名任意层命中;默认无视 .gitignore(CC 的 Glob 同款,与 Grep 相反)。
func NewGlob(base string, gate *permission.Gate) Tool {
	base, _ = filepath.Abs(base)
	return Tool{
		Name:            "glob",
		Description:     "在工作目录内按 glob 模式递归查找文件(** 跨目录),按修改时间新→旧排序返回,最多 100 条。",
		Action:          permission.ActionRead,
		ConcurrencySafe: true,
		Properties: map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "glob 模式,如 '**/*.go'、'src/**/*.ts'、'*.md'",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "可选,限定搜索的子目录,如 'internal'",
			},
		},
		Required: []string{"pattern"},
		Run: func(ctx context.Context, input map[string]any) (string, bool) {
			pattern, _ := input["pattern"].(string)
			if pattern == "" {
				return "错误: 缺少 pattern 参数", true
			}
			scope, _ := input["path"].(string)
			if scope == "" {
				scope = "."
			}
			root, err := resolveIn(base, scope)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			if info, err := os.Stat(root); err != nil || !info.IsDir() {
				return fmt.Sprintf("错误: 目录不存在或不可读: %s", scope), true
			}
			rel, err := filepath.Rel(base, root)
			if err != nil {
				rel = scope
			}
			if d, reason, _ := gate.CheckV2(ctx, permission.Request{
				Tool: "glob", Action: permission.ActionRead,
				AbsPath: root, RelPath: rel,
			}); d == permission.Deny {
				return fmt.Sprintf("错误: 权限拒绝: %s", reason), true
			}
			hits, err := globWalk(base, root, pattern)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			if len(hits) == 0 {
				return "无匹配", false
			}
			total := len(hits)
			truncated := total > globMaxResults
			if truncated {
				hits = hits[:globMaxResults]
			}
			var b strings.Builder
			for _, h := range hits {
				b.WriteString(h)
				b.WriteByte('\n')
			}
			if truncated {
				fmt.Fprintf(&b, "[... 已截断:共命中 %d 个文件,仅显示最新的 %d 个,请收窄 pattern ...]",
					total, globMaxResults)
			}
			return strings.TrimRight(b.String(), "\n"), false
		},
	}
}

// globWalk 递归收集命中 pattern 的文件,返回相对 base 的斜杠路径,
// 按 mtime 新→旧排序(同刻按路径序,保证输出稳定可复现)。
// agent 的工作集通常就是热文件,mtime 排序让最近改过的排前(CC 同款)。
// WalkDir 不跟符号链接、symlink 条目直接跳过,圈内链接指向圈外的逃逸路径被堵死。
func globWalk(base, root, pattern string) ([]string, error) {
	type hit struct {
		path  string
		mtime int64
	}
	var hits []hit
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // 不跟进、不列出:路径圈死优先于搜索覆盖
		}
		if d.IsDir() {
			return nil
		}
		relToRoot, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if permission.GlobMatch(pattern, filepath.ToSlash(relToRoot)) {
			relToBase, err := filepath.Rel(base, p)
			if err != nil {
				relToBase = p
			}
			var mtime int64
			if info, err := d.Info(); err == nil {
				mtime = info.ModTime().UnixNano()
			}
			hits = append(hits, hit{filepath.ToSlash(relToBase), mtime})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].mtime != hits[j].mtime {
			return hits[i].mtime > hits[j].mtime // 新→旧
		}
		return hits[i].path < hits[j].path // 同刻按路径序,输出稳定
	})
	paths := make([]string, len(hits))
	for i, h := range hits {
		paths[i] = h.path
	}
	return paths, nil
}
