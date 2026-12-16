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

	"github.com/HeShen-1/minicode/internal/permission"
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
		Name:            "grep",
		Description:     "在工作目录内递归搜索正则表达式(ripgrep 语义,尊重 .gitignore),默认返回命中的文件列表。",
		Action:          permission.ActionRead,
		ConcurrencySafe: true,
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
		Run: func(ctx context.Context, input map[string]any) (string, bool) {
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
			if d, reason, _ := gate.CheckV2(ctx, permission.Request{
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

// grepWalk 递归收集待搜索文件(绝对路径,扫描用)。rg 默认语义:
//   - 隐藏条目(. 开头,含 .git)整棵跳过
//   - symlink 不跟进(路径圈死优先于搜索覆盖)
//   - 逐目录加载 .gitignore 作为规则栈新层,深层规则压过浅层;
//     被忽略的目录整棵剪枝(git 语义:被排除目录内部不可再反选)
func grepWalk(root string) ([]string, error) {
	var files []string
	var walk func(dir string, scopes []ignoreScope) error
	walk = func(dir string, scopes []ignoreScope) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if rules := parseGitignore(dir); rules != nil {
			scopes = append(scopes, ignoreScope{base: dir, rules: rules})
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue // 隐藏条目(rg 默认跳隐藏)
			}
			if e.Type()&fs.ModeSymlink != 0 {
				continue // 不跟进:路径圈死优先于搜索覆盖
			}
			p := filepath.Join(dir, name)
			if e.IsDir() {
				if ignoredByScopes(scopes, p, true) {
					continue // 忽略目录整棵剪枝
				}
				if err := walk(p, scopes); err != nil {
					return err
				}
				continue
			}
			if !ignoredByScopes(scopes, p, false) {
				files = append(files, p)
			}
		}
		return nil
	}
	return files, walk(root, nil)
}

// ignoreScope 一层 .gitignore:所在目录 + 解析出的规则(文件内原顺序)。
type ignoreScope struct {
	base  string
	rules []ignoreRule
}

// ignoreRule 单条规则:pattern 已剥掉 "!" 前缀与锚定 "/"、尾随 "/";
// anchored=源文以 "/" 开头(只对相对该 scope 目录的整条路径生效);
// dirOnly=源文以 "/" 结尾(只命中目录);negate=反选。
type ignoreRule struct {
	pattern  string
	anchored bool
	dirOnly  bool
	negate   bool
}

// parseGitignore 读取并解析 dir 下的 .gitignore;不存在返回 nil。
// 空行与 # 注释跳过;匹配交给 GlobMatch(无斜杠模式 = 任意层基名命中)。
func parseGitignore(dir string) []ignoreRule {
	data, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil {
		return nil
	}
	var rules []ignoreRule
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(strings.TrimSpace(line), " \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := ignoreRule{}
		if strings.HasPrefix(line, "!") {
			r.negate = true
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimRight(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			r.anchored = true
			line = line[1:]
		}
		if line == "" {
			continue
		}
		r.pattern = line
		rules = append(rules, r)
	}
	return rules
}

// ignoredByScopes 报告 path 是否被忽略:从最深 scope 向外找,
// 第一个给出命中的 scope 说了算(gitignore:深层压过浅层,同层内
// 最后一条命中规则生效,反选即豁免)。
func ignoredByScopes(scopes []ignoreScope, path string, isDir bool) bool {
	for i := len(scopes) - 1; i >= 0; i-- {
		rel, err := filepath.Rel(scopes[i].base, path)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		var hit, negate bool
		for _, r := range scopes[i].rules {
			if r.dirOnly && !isDir {
				continue
			}
			var m bool
			if r.anchored {
				// 锚定模式相对该 scope 目录根定,通配符走同一 glob 匹配器
				// (Review #5):精确臂 GlobMatch(pattern, rel) 对含 "/" 的模式
				// 本就是全路径对齐;不含 "/" 的锚定模式只允许 rel 单段——
				// GlobMatch 的无斜杠基名后缀规则会把 /dist 误中 node/dist。
				// 目录臂 pattern+"/**" 覆盖"命中目录则其内容整体忽略"。
				rooted := !strings.Contains(rel, "/") || strings.Contains(r.pattern, "/")
				m = (rooted && permission.GlobMatch(r.pattern, rel)) ||
					permission.GlobMatch(r.pattern+"/**", rel)
			} else {
				m = permission.GlobMatch(r.pattern, rel)
			}
			if m { // 同 scope 内最后一条命中规则生效(gitignore 语义)
				hit, negate = true, r.negate
			}
		}
		if hit {
			return !negate
		}
	}
	return false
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
