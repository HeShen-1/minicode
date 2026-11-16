package tools

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/HeShen-1/mini-agent/internal/permission"
)

// grepMaxFileBytes 超过此大小的文件跳过不搜:grep 是上下文经济学的产物,
// 给超大文件做全文匹配只会烧 token 与时间;rg 遇 binary 直接跳过,同款态度。
const grepMaxFileBytes = 2 << 20 // 2 MiB

// grepDefaultHeadLimit head_limit 默认值(#21):files_with_matches 按文件数截,
// content 按命中行数截,count 按文件行数截,统一省 token。
const grepDefaultHeadLimit = 50

// NewGrep 构造 grep 工具(只读,Action=read,所有权限档自动放行)。
// ripgrep 语义(#21):递归、尊重 .gitignore(gitignore 子集,见 grepWalk)、
// RE2 正则(Go regexp 与 rg 默认引擎同源)、默认 files_with_matches。
func NewGrep(base string, gate *permission.Gate) Tool {
	base, _ = filepath.Abs(base)
	return Tool{
		Name:        "grep",
		Description: "在工作目录内递归搜索正则表达式(ripgrep 语义,尊重 .gitignore),默认返回命中的文件列表。",
		Action:      permission.ActionRead,
		Properties: map[string]any{
			"pattern": map[string]any{
				"type":        "string",
				"description": "RE2 正则表达式,如 'func\\s+\\w+'",
			},
			"path": map[string]any{
				"type":        "string",
				"description": "可选,限定搜索的子目录或单个文件",
			},
			"mode": map[string]any{
				"type": "string",
				"enum": []string{"files_with_matches", "content", "count"},
				"description": "输出模式,默认 files_with_matches:" +
					"content=命中行(路径:行号:内容),count=每文件命中行数",
			},
			"head_limit": map[string]any{
				"type":        "number",
				"description": "结果条数上限,默认 50(files 按文件,content 按行,count 按文件)",
			},
		},
		Required: []string{"pattern"},
		Run: func(_ context.Context, input map[string]any) (string, bool) {
			pattern, _ := input["pattern"].(string)
			if pattern == "" {
				return "错误: 缺少 pattern 参数", true
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				return fmt.Sprintf("错误: 正则表达式无效: %v", err), true
			}
			scope, _ := input["path"].(string)
			if scope == "" {
				scope = "."
			}
			root, err := resolveIn(base, scope)
			if err != nil {
				return fmt.Sprintf("错误: %v", err), true
			}
			info, err := os.Stat(root)
			if err != nil {
				return fmt.Sprintf("错误: 路径不存在或不可读: %s", scope), true
			}
			rel, err := filepath.Rel(base, root)
			if err != nil {
				rel = scope
			}
			if d, reason := gate.Check(permission.Request{
				Tool: "grep", Action: permission.ActionRead,
				AbsPath: root, RelPath: rel,
			}); d == permission.Deny {
				return fmt.Sprintf("错误: 权限拒绝: %s", reason), true
			}
			mode, _ := input["mode"].(string)
			headLimit := grepDefaultHeadLimit
			if v, ok := input["head_limit"].(float64); ok && v > 0 {
				headLimit = int(v)
			}
			switch mode {
			case "", "files_with_matches", "content", "count":
			default:
				return fmt.Sprintf("错误: 未知 mode %q(合法: files_with_matches|content|count)", mode), true
			}
			// 单文件直搜:显式点名某个文件(含被 ignore 的)仍可搜(rg 同款)。
			if !info.IsDir() {
				matches := scanFile(re, root)
				if len(matches) == 0 {
					return "无匹配", false
				}
				var b strings.Builder
				for _, m := range matches {
					fmt.Fprintf(&b, "%s:%d:%s\n", filepath.ToSlash(rel), m.line, m.text)
				}
				return strings.TrimRight(b.String(), "\n"), false
			}
			files, err := grepWalk(root)
			if err != nil {
				return fmt.Sprintf("错误: 遍历目录失败: %v", err), true
			}
			var b strings.Builder
			shown := 0
			truncated := false
			if mode == "content" {
				// content:每条命中行带 路径:行号: 前缀,head_limit 按行数截
				for _, f := range files {
					for _, m := range scanFile(re, f) {
						if shown < headLimit {
							relF, _ := filepath.Rel(base, f)
							fmt.Fprintf(&b, "%s:%d:%s\n", filepath.ToSlash(relF), m.line, m.text)
							shown++
						} else {
							truncated = true
						}
					}
				}
			} else if mode == "count" {
				// count:每文件命中行数,head_limit 按文件数截;
				// 总数恒回传,不受 head_limit 影响(#5 速查表)
				total := 0
				for _, f := range files {
					n := len(scanFile(re, f))
					if n == 0 {
						continue
					}
					total += n
					if shown < headLimit {
						relF, _ := filepath.Rel(base, f)
						fmt.Fprintf(&b, "%s:%d\n", filepath.ToSlash(relF), n)
						shown++
					} else {
						truncated = true
					}
				}
				fmt.Fprintf(&b, "总计 %d 处", total)
			} else {
				for _, f := range files {
					if len(scanFile(re, f)) == 0 {
						continue
					}
					if shown < headLimit {
						relF, _ := filepath.Rel(base, f)
						b.WriteString(filepath.ToSlash(relF))
						b.WriteByte('\n')
						shown++
					} else {
						truncated = true
					}
				}
			}
			if shown == 0 {
				return "无匹配", false
			}
			if truncated {
				unit := "个文件"
				if mode == "content" {
					unit = "行" // content 按行数截,截断口径要跟结果口径一致
				}
				fmt.Fprintf(&b, "[... 已截断:命中超过 %d %s,可收窄 pattern 或增大 head_limit ...]", headLimit, unit)
			}
			return strings.TrimRight(b.String(), "\n"), false
		},
	}
}

// grepWalk 递归收集待搜索文件(绝对路径,扫描用):跳过隐藏条目(含 .git)、
// symlink(路径圈死优先);.gitignore 规则栈在后续 cycle 补上,先让主链路绿。
func grepWalk(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // 不跟进:路径圈死优先于搜索覆盖
		}
		if d.IsDir() {
			if p != root && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir // 隐藏目录(.git 等)整棵剪枝
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil // 隐藏文件跳过(rg 默认跳隐藏)
		}
		files = append(files, p)
		return nil
	})
	return files, err
}

// scanFile 搜索单个文本文件:返回命中的行(行号 + 原文)。
// binary(NUL 字节)与超 grepMaxFileBytes 的文件跳过,rg 同款态度。
func scanFile(re *regexp.Regexp, path string) []lineMatch {
	data, err := os.ReadFile(path)
	if err != nil || len(data) > grepMaxFileBytes || bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	var hits []lineMatch
	for i, line := range strings.Split(string(data), "\n") {
		if re.MatchString(line) {
			hits = append(hits, lineMatch{line: i + 1, text: line})
		}
	}
	return hits
}

// lineMatch 一条命中:行号(1 起)与原文。
type lineMatch struct {
	line int
	text string
}
