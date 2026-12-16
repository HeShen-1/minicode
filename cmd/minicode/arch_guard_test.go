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

// 架构棘轮测试：把 AGENTS.md 和 ADR-0001 里原本只靠人工评审检查的硬规则变成机械门禁。
// 历史存量债用“棘轮表”冻结：存量不得膨胀，拆完降到线以下后测试会提醒从表里删掉，永久锁死成果。

// legacyStatusThemeReaders 是 ADR-0001 绞杀式迁移完成前仍在代码里读取全局 statusTheme 的遗留文件清单。
// 新文件一律禁止直接读取 statusTheme；每完成一刀迁移，把对应文件从此表删除。
var legacyStatusThemeReaders = map[string]bool{
	"banner.go":            true,
	"keytable.go":          true,
	"linesource.go":        true,
	"linesource_perm.go":   true,
	"main.go":              true,
	"queue.go":             true,
	"repl.go":              true,
	"repl_screen.go":       true,
	"repl_setup.go":        true,
	"slash.go":             true,
	"stats.go":             true,
	"statusline.go":        true, // 全局定义与适配器本身
	"todopanel.go":         true,
	"transcript_viewer.go": true,
	"viewer.go":            true,
}

// TestArchStatusThemeReaderRatchet 守住 ADR-0001「新代码不得新增对全局 statusTheme 的读取」。
// 用 AST 检查真实标识符引用，避免注释里的 "statusTheme" 造成误报。
func TestArchStatusThemeReaderRatchet(t *testing.T) {
	seen := map[string]bool{}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("读取 cmd/minicode 目录失败: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", name, err)
		}
		readsGlobal := false
		ast.Inspect(file, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if ok && id.Name == "statusTheme" {
				readsGlobal = true
				return false
			}
			return true
		})
		if readsGlobal {
			seen[name] = true
			if !legacyStatusThemeReaders[name] {
				t.Errorf("ADR-0001 违规: cmd/minicode/%s 新增了对包级全局 statusTheme 的引用（请改为显式入参或走适配器）", name)
			}
		}
	}
	for legacy := range legacyStatusThemeReaders {
		if !seen[legacy] {
			t.Errorf("棘轮收紧提醒: cmd/minicode/%s 已不再引用 statusTheme，请将其从 arch_guard_test.go 的 legacyStatusThemeReaders 删除", legacy)
		}
	}
}

// maxNonTestFileLines 对应 AGENTS.md「超过 800 行的文件不再加新功能——先拆新模块再继续」。
const maxNonTestFileLines = 800

// legacyOversizedFiles 冻结历史上已超 800 行的存量文件行数上限（只许减、不许增）。
// #94 第 7 刀拆薄 box_state.go 后删除该条目。
var legacyOversizedFiles = map[string]int{
	"cmd/minicode/box_state.go": 836,
}

var skipWalkDirs = map[string]bool{
	".git":    true,
	".claude": true,
	"bin":     true,
	"sandbox": true,
	"test":    true,
	"vendor":  true,
}

// TestArchFileSizeRatchet 守住 AGENTS.md 单文件 800 行红线，防止再次出现 887 行 main.go / 872 行 repl.go 式返工拆分。
func TestArchFileSizeRatchet(t *testing.T) {
	root := filepath.Join("..", "..")
	seenLegacy := map[string]bool{}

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
		if capLines, isLegacy := legacyOversizedFiles[rel]; isLegacy {
			seenLegacy[rel] = true
			if lines > capLines {
				t.Errorf("AGENTS.md 文件上限违规: %s 为 %d 行（存量棘轮上限 %d）——请先拆新模块再加功能", rel, lines, capLines)
			} else if lines <= maxNonTestFileLines {
				t.Errorf("棘轮收紧提醒: %s 已降至 %d 行（<= %d），请将其从 arch_guard_test.go 的 legacyOversizedFiles 删除",
					rel, lines, maxNonTestFileLines)
			}
			return nil
		}
		if lines > maxNonTestFileLines {
			t.Errorf("AGENTS.md 文件上限违规: %s 为 %d 行（上限 %d）——请先拆新模块再加功能", rel, lines, maxNonTestFileLines)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描仓库 Go 文件行数失败: %v", err)
	}
	for legacy := range legacyOversizedFiles {
		if !seenLegacy[legacy] {
			t.Errorf("棘轮收紧提醒: %s 已不存在，请将其从 arch_guard_test.go 的 legacyOversizedFiles 删除", legacy)
		}
	}
}

const archModulePrefix = "github.com/HeShen-1/minicode/"

// coreSemanticPackages 是必须与 UI/渲染层保持零耦合的核心数据与业务包。
// 对应 CODING_STANDARDS.md 第 2 节「语义数据与渲染边界分离」及 docs/agent-harness-standards-research.md。
var coreSemanticPackages = map[string]bool{
	"internal/agent":      true,
	"internal/attach":     true,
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

// TestArchNoDirectStdoutInInternal 守卫三轨输出契约（Pipe / TTY Line-Mode / Alt-Screen）：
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
				t.Errorf("三轨输出边界违规: %s:%d 禁止直接调用 %s.%s（请经 Writer/sink 返回宿主渲染）",
					relPath, pos.Line, id.Name, sel.Sel.Name)
			}
			if inSlice(osAliases, id.Name) && sel.Sel.Name == "Stdout" {
				pos := fset.Position(sel.Pos())
				t.Errorf("三轨输出边界违规: %s:%d 禁止直接引用 %s.Stdout（请由调用方显式注入 io.Writer）",
					relPath, pos.Line, id.Name)
			}
			return true
		})
	})
}
