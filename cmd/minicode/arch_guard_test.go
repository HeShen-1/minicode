package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// maxNonTestFileLines 对应 AGENTS.md「超过 800 行的文件不再加新功能——先拆新模块再继续」。
const maxNonTestFileLines = 800

var skipWalkDirs = map[string]bool{
	".git":    true,
	".claude": true,
	"bin":     true,
	"sandbox": true,
	"test":    true,
	"vendor":  true,
}

// TestArchFileSizeRatchet 守住 AGENTS.md 单文件 800 行红线（零存量豁免）。
func TestArchFileSizeRatchet(t *testing.T) {
	root := filepath.Join("..", "..")

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if skipWalkDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := bytes.Count(raw, []byte{'\n'})
		if len(raw) > 0 && raw[len(raw)-1] != '\n' {
			lines++
		}
		if lines > maxNonTestFileLines {
			t.Errorf("AGENTS.md 文件上限违规: %s 为 %d 行（上限 %d）——请先拆新模块再加功能", rel, lines, maxNonTestFileLines)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描仓库 Go 文件行数失败: %v", err)
	}
}

const archModulePrefix = "github.com/HeShen-1/minicode/"

// coreSemanticPackages 是必须与 UI/渲染层保持零耦合的核心数据与业务包。
// 对应 CODING_STANDARDS.md 第 2 节「语义数据与渲染边界分离」及 docs/agent-harness-standards-research.md。
var coreSemanticPackages = map[string]bool{
	"internal/agent":      true,
	"internal/attach":     true,
	"internal/buildinfo":  true,
	"internal/config":     true,
	"internal/diff":       true,
	"internal/history":    true,
	"internal/llm":        true,
	"internal/mcp":        true,
	"internal/permission": true,
	"internal/runner":     true,
	"internal/sessions":   true,
	"internal/task":       true,
	"internal/textcut":    true,
	"internal/todos":      true,
	"internal/tools":      true,
}

var uiPresentationImportPrefixes = []string{
	archModulePrefix + "internal/ui",
	archModulePrefix + "internal/tui",
	archModulePrefix + "internal/theme",
	archModulePrefix + "internal/mdrender",
	archModulePrefix + "internal/keybind",
	archModulePrefix + "internal/syntax",
	archModulePrefix + "internal/uiconfig",
	"charm.land/lipgloss",
	"charm.land/bubbletea",
	"charm.land/bubbles",
}

// agentForbiddenUpperImports 守住 AGENTS.md「internal/agent 是心脏」的解耦边界，
// 防止上层配置/会话/子代理/评测编排反向侵入执行循环。
var agentForbiddenUpperImports = []string{
	archModulePrefix + "internal/config",
	archModulePrefix + "internal/sessions",
	archModulePrefix + "internal/mcp",
	archModulePrefix + "internal/task",
	archModulePrefix + "internal/eval",
}

func walkInternalGoFiles(t *testing.T, fn func(relPath, relPkg string, fset *token.FileSet, file *ast.File)) {
	t.Helper()
	internalRoot := filepath.Join("..", "..", "internal")
	err := filepath.WalkDir(internalRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		relFromRoot, err := filepath.Rel(filepath.Join("..", ".."), path)
		if err != nil {
			return err
		}
		relPath := filepath.ToSlash(relFromRoot)
		relPkg := filepath.ToSlash(filepath.Dir(relFromRoot))
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", relPath, err)
		}
		fn(relPath, relPkg, fset, file)
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 internal/ Go 文件失败: %v", err)
	}
}

func matchImportPrefix(imp, prefix string) bool {
	return imp == prefix || strings.HasPrefix(imp, prefix+"/")
}

// TestArchPackageDependencyDAG 机械守卫包依赖方向与语义/渲染边界：
// 1) 任何 internal/** 不得反向依赖 cmd/；
// 2) 核心数据/业务包不得直接导入 UI 与渲染依赖；
// 3) internal/agent 不得依赖 config/sessions/mcp/task/eval 等上层编排包。
func TestArchPackageDependencyDAG(t *testing.T) {
	walkInternalGoFiles(t, func(relPath, relPkg string, _ *token.FileSet, file *ast.File) {
		for _, impSpec := range file.Imports {
			impPath, err := strconv.Unquote(impSpec.Path.Value)
			if err != nil {
				t.Fatalf("解析 %s 的 import %s 失败: %v", relPath, impSpec.Path.Value, err)
			}
			if matchImportPrefix(impPath, archModulePrefix+"cmd") {
				t.Errorf("依赖方向违规: %s 禁止导入上层命令包 %q", relPath, impPath)
			}
			if coreSemanticPackages[relPkg] {
				for _, uiPrefix := range uiPresentationImportPrefixes {
					if matchImportPrefix(impPath, uiPrefix) {
						t.Errorf("语义/渲染边界违规: 核心业务包 %s (%s) 禁止导入展示层依赖 %q", relPkg, relPath, impPath)
					}
				}
			}
			if relPkg == "internal/agent" {
				for _, bad := range agentForbiddenUpperImports {
					if matchImportPrefix(impPath, bad) {
						t.Errorf("agent 心脏解耦违规: %s 禁止导入上层编排包 %q（请改用接口注入）", relPath, impPath)
					}
				}
			}
		}
	})
}

// TestArchCoreTransitiveUIDependencies 防止核心经共享包间接引入 UI，使用 Go
// 构建图也能检查外部模块的传递依赖。完整导入路径避免误伤 regexp/syntax。
func TestArchCoreTransitiveUIDependencies(t *testing.T) {
	packages := make([]string, 0, len(coreSemanticPackages))
	for pkg := range coreSemanticPackages {
		packages = append(packages, "./"+pkg)
	}
	sort.Strings(packages)
	args := append([]string{"list", "-f", "{{.ImportPath}}{{range .Deps}} {{.}}{{end}}"}, packages...)
	cmd := exec.Command("go", args...)
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("读取 Go 依赖图失败: %v\n%s", err, out)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		pkg, deps, _ := strings.Cut(line, " ")
		for _, dep := range strings.Fields(deps) {
			for _, prefix := range uiPresentationImportPrefixes {
				if matchImportPrefix(dep, prefix) {
					t.Errorf("语义/渲染传递依赖违规: %s 依赖展示层 %q", pkg, dep)
				}
			}
		}
	}
}

// TestArchNoDirectStdoutInInternal 守卫输出边界：
// internal/ 下除评测驱动 internal/eval 外，非测试代码一律禁止直接写 os.Stdout 或调用 fmt.Print*，
// 所有输出必须经回调/sink/Writer 由宿主统一编排，避免污染管道字节或破坏终端布局。
func TestArchNoDirectStdoutInInternal(t *testing.T) {
	walkInternalGoFiles(t, func(relPath, relPkg string, fset *token.FileSet, file *ast.File) {
		if relPkg == "internal/eval" || strings.HasPrefix(relPkg, "internal/eval/") {
			return
		}
		var fmtAliases, osAliases []string
		for _, impSpec := range file.Imports {
			impPath, err := strconv.Unquote(impSpec.Path.Value)
			if err != nil {
				t.Fatalf("解析 %s 的 import %s 失败: %v", relPath, impSpec.Path.Value, err)
			}
			alias := ""
			if impSpec.Name != nil {
				alias = impSpec.Name.Name
			}
			switch impPath {
			case "fmt":
				if alias == "" {
					alias = "fmt"
				}
				if alias != "_" && alias != "." {
					fmtAliases = append(fmtAliases, alias)
				}
			case "os":
				if alias == "" {
					alias = "os"
				}
				if alias != "_" && alias != "." {
					osAliases = append(osAliases, alias)
				}
			}
		}
		if len(fmtAliases) == 0 && len(osAliases) == 0 {
			return
		}
		inSlice := func(list []string, target string) bool {
			for _, item := range list {
				if item == target {
					return true
				}
			}
			return false
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if inSlice(fmtAliases, id.Name) && (sel.Sel.Name == "Print" || sel.Sel.Name == "Printf" || sel.Sel.Name == "Println") {
				pos := fset.Position(sel.Pos())
				t.Errorf("输出边界违规: %s:%d 禁止直接调用 %s.%s（请经 Writer/sink 返回宿主渲染）",
					relPath, pos.Line, id.Name, sel.Sel.Name)
			}
			if inSlice(osAliases, id.Name) && sel.Sel.Name == "Stdout" {
				pos := fset.Position(sel.Pos())
				t.Errorf("输出边界违规: %s:%d 禁止直接引用 %s.Stdout（请由调用方显式注入 io.Writer）",
					relPath, pos.Line, id.Name)
			}
			return true
		})
	})
}

// TestArchUINoDirectConfigImport 永久守卫 M4-B1 边界：
// internal/ui（含非测试与 *_test.go）禁止直接导入 internal/config，
// 配置探测、预设列表与校验规则均由宿主经 DTO 与回调注入（不限制经 runner/sessions 的传递依赖）。
func TestArchUINoDirectConfigImport(t *testing.T) {
	root := filepath.Join("..", "..")
	uiRoot := filepath.Join(root, "internal", "ui")
	checked := 0

	err := filepath.WalkDir(uiRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		checked++
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", rel, err)
		}
		for _, impSpec := range file.Imports {
			impPath, err := strconv.Unquote(impSpec.Path.Value)
			if err != nil {
				t.Fatalf("解析 %s 的 import %s 失败: %v", rel, impSpec.Path.Value, err)
			}
			if matchImportPrefix(impPath, archModulePrefix+"internal/config") {
				t.Errorf("UI/配置解耦违规: %s 禁止直接导入 %q（请改由宿主经 DTO/回调注入）", rel, impPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 internal/ui Go 文件失败: %v", err)
	}
	if checked == 0 {
		t.Fatal("未扫描到任何 internal/ui/*.go 文件，请检查架构门禁路径")
	}
}
