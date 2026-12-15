package tui_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ADR-0001 机械门禁：internal/tui 及所有子包必须是无状态、无全局、无 IO 的纯函数组件。
// 此前靠手工 `grep -rn '^var ' internal/tui` 巡检（.handoff/HANDOFF.md），
// 固化为单测后每次 go test ./... 自动拦截回归。

const modulePrefix = "github.com/HeShen-1/minicode/"

var forbiddenInternalImports = []string{
	modulePrefix + "cmd/",
	modulePrefix + "internal/agent",
	modulePrefix + "internal/config",
	modulePrefix + "internal/eval",
	modulePrefix + "internal/llm",
	modulePrefix + "internal/mcp",
	modulePrefix + "internal/sessions",
	modulePrefix + "internal/task",
	modulePrefix + "internal/tools",
}

var forbiddenIOImports = map[string]bool{
	"io":       true,
	"net":      true,
	"net/http": true,
	"os":       true,
	"os/exec":  true,
}

func walkTUISourceFiles(t *testing.T, fn func(relPath string, fset *token.FileSet, file *ast.File)) {
	t.Helper()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", path, err)
		}
		fn(filepath.ToSlash(path), fset, file)
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 internal/tui 失败: %v", err)
	}
}

// TestArchZeroPackageLevelVars 守住 ADR-0001「internal/tui 零包级 var」不变量。
func TestArchZeroPackageLevelVars(t *testing.T) {
	walkTUISourceFiles(t, func(relPath string, fset *token.FileSet, file *ast.File) {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			pos := fset.Position(gen.Pos())
			t.Errorf("ADR-0001 违规: internal/tui/%s:%d 存在包级 var 声明（纯函数组件禁止包级状态）", relPath, pos.Line)
		}
	})
}

// TestArchImportBoundaries 守住 ADR-0001 依赖边界：
// 1) 不得依赖 agent/config/sessions/tools/mcp/task/llm/eval/cmd；
// 2) 不得做文件系统/进程/网络 IO；
// 3) 叶子组件包（internal/tui/<leaf>）之间互不依赖，共享助手放根包 internal/tui。
func TestArchImportBoundaries(t *testing.T) {
	walkTUISourceFiles(t, func(relPath string, _ *token.FileSet, file *ast.File) {
		dir := filepath.ToSlash(filepath.Dir(relPath))
		leaf := ""
		if dir != "." {
			leaf = strings.Split(dir, "/")[0]
		}
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("解析 import %s 失败: %v", imp.Path.Value, err)
			}
			if forbiddenIOImports[path] {
				t.Errorf("ADR-0001 违规: internal/tui/%s 禁止导入 IO 包 %q", relPath, path)
			}
			for _, bad := range forbiddenInternalImports {
				if path == bad || strings.HasPrefix(path, bad+"/") {
					t.Errorf("ADR-0001 违规: internal/tui/%s 禁止依赖上层/业务包 %q", relPath, path)
				}
			}
			const tuiSubPrefix = modulePrefix + "internal/tui/"
			if leaf != "" && strings.HasPrefix(path, tuiSubPrefix) {
				targetLeaf := strings.Split(strings.TrimPrefix(path, tuiSubPrefix), "/")[0]
				if targetLeaf != leaf {
					t.Errorf("ADR-0001 违规: 叶子包 internal/tui/%s (%s) 禁止依赖兄弟叶子包 %q（共享逻辑应上提至 internal/tui）",
						leaf, relPath, path)
				}
			}
		}
	})
}

// TestArchNoHardcodedColorLiterals 守卫语义主题令牌规范：
// internal/tui 及所有叶子子包禁止向 lipgloss.Color(...) 传入硬编码字符串字面量（如 "#ff0000" / "7"），
// 所有色值必须经由 theme.Theme 语义字段传入，确保明暗主题、plain 降级与 .claude/tui-preview.html 真值一致。
func TestArchNoHardcodedColorLiterals(t *testing.T) {
	walkTUISourceFiles(t, func(relPath string, fset *token.FileSet, file *ast.File) {
		var lipglossAliases []string
		for _, imp := range file.Imports {
			impPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("解析 import %s 失败: %v", imp.Path.Value, err)
			}
			if impPath == "charm.land/lipgloss/v2" || impPath == "github.com/charmbracelet/lipgloss" {
				alias := "lipgloss"
				if imp.Name != nil {
					alias = imp.Name.Name
				}
				if alias != "_" && alias != "." {
					lipglossAliases = append(lipglossAliases, alias)
				}
			}
		}
		if len(lipglossAliases) == 0 {
			return
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Color" {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			matched := false
			for _, alias := range lipglossAliases {
				if id.Name == alias {
					matched = true
					break
				}
			}
			if !matched {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok {
				pos := fset.Position(call.Pos())
				t.Errorf("语义主题令牌违规: internal/tui/%s:%d 禁止向 %s.Color 传入硬编码字面量 %s（请使用 theme.Theme 语义字段）",
					relPath, pos.Line, id.Name, lit.Value)
			}
			return true
		})
	})
}
