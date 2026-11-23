package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/permission"
)

// NewReadFile 构造 read_file 工具,读写圈死在 base 目录内。
// 路径圈死:resolve 符号链接后必须仍落在 base 里——../、绝对路径、
// 指向圈外的符号链接全部拒绝(能力可枚举 → 空间白名单,stage-1 笔记)。
// 读动作过权限门保持统一(#17:读默认全开,门只做登记,不拦读)。
func NewReadFile(base string, gate *permission.Gate) Tool {
	return NewReadFileTracked(base, gate, nil)
}

// NewReadFileTracked read_file + read-before-edit 登记(#20):读成功即把
// 解析后的绝对路径喂进登记簿,edit_file 靠它判断"会话读过没"。
// reads 为 nil 时不登记(评测路径,eval 不注册 edit_file,无需簿)。
func NewReadFileTracked(base string, gate *permission.Gate, reads *ReadTracker) Tool {
	base, _ = filepath.Abs(base)
	return Tool{
		Name:        "read_file",
		Description: "读取工作目录内的一个文本文件。单次最多 45 行(可配 [agent].tool_output_max_lines 调大);长文件用 offset 翻页,返回带「共 N 行 + 下一步 offset」指引。",
		Action:      permission.ActionRead,
		Properties: map[string]any{
			"path": map[string]any{
				"type":        "string",
				"description": "相对工作目录的路径,如 'sample.txt'",
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "起始行号(1 起始),默认 1",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "本次读取行数,默认与上限相同(缺省 45)",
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
			reads.Mark(target) // 读成功才登记(#20):分页读也算读过,防呆靠 edit 唯一性兜底

			// 分页(#30,#5 建议):窗口读取 + 下一步指引。
			// 窗口 ≤ readMaxLines(),保证指引行落在 history.Truncate 的窗口内不被吃掉。
			lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
			// 直接调用传 Go int,JSON 解码给 float64——两种都收。
			toInt := func(v any) (int, bool) {
				switch n := v.(type) {
				case int:
					return n, true
				case int64:
					return int(n), true
				case float64:
					return int(n), true
				}
				return 0, false
			}
			offset := 1
			if v, ok := toInt(input["offset"]); ok && v >= 1 {
				offset = v
			}
			maxLines := readMaxLines()
			limit := maxLines
			if v, ok := toInt(input["limit"]); ok && v >= 1 {
				limit = v
			}
			if limit > maxLines {
				limit = maxLines
			}
			total := len(lines)
			if offset > total {
				return fmt.Sprintf("错误: offset=%d 超出范围,该文件共 %d 行;用 offset≤%d 重读", offset, total, total), true
			}
			end := offset + limit - 1
			if end > total {
				end = total
			}
			window := strings.Join(lines[offset-1:end], "\n")
			if end < total {
				window += fmt.Sprintf("\n[共 %d 行,已读 %d-%d;继续读:offset=%d]", total, offset, end, end+1)
			}
			return history.Truncate(window), false
		},
	}
}

// readMaxLines 单次读取上限:由 history 的封顶行数推导(缺省 50 - 5 = 45 行),
// 留几行余量给「共 N 行 + 下一步 offset」指引,让指引永不被截断器吃掉。
// [agent].tool_output_max_lines 调大后这里自动跟上,不必再改代码。
func readMaxLines() int {
	lines, _ := history.Limits()
	if n := lines - 5; n > 0 {
		return n
	}
	return 1
}

// ResolveIn 是 resolveIn 的导出面:read-before-edit 的 resume 重建(#20)
// 需要把事件流里的原始 path 归一成与活会话相同的绝对路径身份;
// cmd 层的 @ 附件(#44A)也走它,沙箱判界全仓只有这一个实现。
func ResolveIn(base, path string) (string, error) {
	return resolveIn(base, path)
}

// resolveIn 把 path 解析进 base 圈内;越界返回错误(EvalSymlinks 跟随
// 符号链接后再判界,防"圈内链接指向圈外")。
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
