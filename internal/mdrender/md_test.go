package mdrender

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 渲染结构:标题去 # 加粗、列表换 •、引用带 │、行内标记吃掉符号;
// plain 主题零 SGR 但结构仍在。
func TestRenderStructures(t *testing.T) {
	th := theme.Plain()
	out := Render("## 标题\n\n**粗** 与 *斜* 与 `码`\n\n- 甲\n- 乙\n\n> 引用一句", th)
	if strings.Contains(out, "##") || strings.Contains(out, "**") || strings.Contains(out, "- 甲") {
		t.Fatalf("标记符号必须被吃掉, got %q", out)
	}
	if !strings.Contains(out, "标题") || !strings.Contains(out, "粗") || !strings.Contains(ansi.Strip(out), "• 甲") {
		t.Fatalf("结构必须保留, got %q", out)
	}
	// plain 契约:结构属性(粗/斜)可用,**颜色**零——TTY 的 plain 是
	// "纯结构",不是无渲染;管道路径根本不走这里。
	if strings.Contains(out, "\x1b[38") {
		t.Fatalf("plain 零颜色序列, got %q", out)
	}

	sp := theme.Eclipse()
	out = Render("# H1\n\n## H2\n\n`code`", sp)
	if !strings.Contains(out, "\x1b[1;") { // 加粗属性与颜色合并成单个 SGR
		t.Fatalf("主题色板下标题加粗, got %q", out)
	}
	if !strings.Contains(out, "38;2;255;209;102mH1") { // H1 走 accent(与加粗合并成单个 SGR)
		t.Fatalf("H1 用 accent 色, got %q", out)
	}
	if !strings.Contains(out, "code") || strings.Contains(out, "`") {
		t.Fatalf("行内码符号吃掉内容保留, got %q", out)
	}
}

// 围栏码块:内部原样(含空行),未闭合也整块按码块吐出。
func TestRenderCodeFence(t *testing.T) {
	out := Render("```go\nfunc A() {\n\n\treturn\n```", theme.Plain())
	if !strings.Contains(out, "func A() {") || !strings.Contains(out, "return") {
		t.Fatalf("码块内容原样, got %q", out)
	}
	if strings.Contains(out, "```") {
		t.Fatalf("围栏标记吃掉, got %q", out)
	}
	open := Render("正文\n\n```\ncode line", theme.Plain())
	if !strings.Contains(open, "code line") {
		t.Fatalf("未闭合码块也吐出, got %q", open)
	}
}

// 链接:[文](址) → 文 (址)。
func TestRenderLink(t *testing.T) {
	out := Render("见 [文档](https://example.com) 详述", theme.Plain())
	if !strings.Contains(out, "文档 (https://example.com)") || strings.Contains(out, "[") {
		t.Fatalf("链接展开, got %q", out)
	}
}

// 不完整标记(单个 *、孤立 `)原样保留不吞字。
func TestRenderLeavesLoneMarkers(t *testing.T) {
	out := Render("3 * 4 = 12 与单个 ` 反引号", theme.Plain())
	if !strings.Contains(out, "3 * 4 = 12") || !strings.Contains(out, "`") {
		t.Fatalf("孤立标记保留, got %q", out)
	}
}

// 表格 / 有序列表编号 / 任务列表(用户 2026-11-24 反馈"markdown 未渲染"):
// 三类高频结构此前原样落地,视觉上等于没渲染。
func TestRenderTableOrderedListTask(t *testing.T) {
	th := theme.Plain()
	out := Render("| 名字 | 说明 |\n|---|---|\n| foo | 甲 |\n| bar | 乙 |", th)
	if strings.Contains(out, "|---|") || strings.Contains(out, "| foo |") {
		t.Fatalf("表格标记必须被吃掉, got %q", out)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 4 {
		t.Fatalf("表头 + 横线 + 2 数据行, got %d 行: %q", len(lines), out)
	}
	if !strings.Contains(lines[1], "───┼───") {
		t.Fatalf("表头下应是横线分隔, got %q", lines[1])
	}
	// 列对齐:两个数据行的第二列起点必须相同
	if c1, c2 := strings.Index(lines[2], "│"), strings.Index(lines[3], "│"); c1 != c2 {
		t.Fatalf("列未对齐: %q vs %q", lines[2], lines[3])
	}

	out = Render("1. 第一步\n2. 第二步\n3. 第三步", th)
	if !strings.Contains(ansi.Strip(out), "1. 第一步") || !strings.Contains(ansi.Strip(out), "3. 第三步") {
		t.Fatalf("有序列表保留编号, got %q", out)
	}
	if strings.Contains(ansi.Strip(out), "• 第一步") {
		t.Fatalf("有序列表不该画成 •, got %q", out)
	}

	out = Render("- [ ] 待办\n- [x] 已完成", th)
	s := ansi.Strip(out)
	if !strings.Contains(s, "☐ 待办") || !strings.Contains(s, "☑ 已完成") || strings.Contains(s, "[ ]") {
		t.Fatalf("任务列表画成 ☐/☑, got %q", out)
	}
}

// 表格单元格内含行内标记(粗体/行内码)时,对齐按显示宽度算,不被 SGR 序列干扰。
func TestRenderTableCellInline(t *testing.T) {
	out := Render("| a | b |\n|---|---|\n| `x` | **y** |", theme.Eclipse())
	lines := strings.Split(out, "\n")
	if len(lines) != 3 {
		t.Fatalf("got %q", out)
	}
	l0, l2 := ansi.Strip(lines[0]), ansi.Strip(lines[2])
	if c1, c2 := strings.Index(l0, "│"), strings.Index(l2, "│"); c1 != c2 {
		t.Fatalf("含样式单元格列未对齐: %q vs %q", lines[0], lines[2])
	}
}

// 宽表格在受限终端宽度下按列宽自适应折行：每行显示宽度不得超过 width-1，
// 表头分隔线占单行，且折行后的续行竖线 │ 与表头严格对齐。
func TestRenderTableFitsTerminalWidthAndWrapsCells(t *testing.T) {
	md := "| 方向 | 涉及文件 |\n|---|---|\n" +
		"| 主题收尾 | `internal/theme/theme.go`、`spec_test.go`、`.claude/tui-preview.html`、`theme_test.go` |\n" +
		"| 工程化 | `CODING_STANDARDS.md`、`.githooks/pre-commit`、`scripts/check.sh`、`Makefile`、`make check` |"

	for _, w := range []int{70, 90} {
		out := RenderWidth(md, theme.Daylight(), w)
		lines := strings.Split(out, "\n")
		if len(lines) <= 4 {
			t.Fatalf("width=%d 宽单元格应自动折行成多行，实得 %d 行:\n%s", w, len(lines), ansi.Strip(out))
		}
		if strings.Count(out, "┼") != 1 {
			t.Fatalf("width=%d 表头分隔线应仅 1 行，got:\n%s", w, ansi.Strip(out))
		}
		wantCol := -1
		for i, line := range lines {
			plain := ansi.Strip(line)
			if lw := len([]rune(plain)); lw > 0 {
				// 校验显示列宽不超过终端宽度（不触发终端自动折行）
				if dw := displayWidth(plain); dw >= w {
					t.Errorf("width=%d 第 %d 行显示宽 %d >= %d: %q", w, i, dw, w, plain)
				}
			}
			sep := "│"
			if i == 1 {
				sep = "┼"
			}
			idx := strings.Index(plain, sep)
			if idx < 0 {
				t.Fatalf("width=%d 第 %d 行缺少列分隔符 %s: %q", w, i, sep, plain)
			}
			col := displayWidth(plain[:idx])
			if wantCol < 0 {
				wantCol = col
			} else if col != wantCol {
				t.Errorf("width=%d 第 %d 行分隔符列 %d ≠ 表头列 %d: %q", w, i, col, wantCol, plain)
			}
		}
	}
}

func displayWidth(s string) int {
	return ansi.StringWidth(s)
}

// 行内反引号按语义分类着色：文件、命令、代码符号、议题/状态各用不同颜色，
// 避免全屏关键信息清一色发黄；plain 主题保持零颜色 SGR。
func TestInlineCodeSemanticColors(t *testing.T) {
	for _, th := range []theme.Theme{theme.Daylight(), theme.Eclipse()} {
		fileOut := Render("`internal/theme/theme.go`", th)
		cmdOut := Render("`make check`", th)
		symOut := Render("`TestArchFileSizeRatchet`", th)
		issueOut := Render("`#108`", th)
		errOut := Render("`FAIL`", th)

		sgrBefore := func(s, token string) string {
			pos := strings.Index(s, token)
			if pos < 0 {
				return ""
			}
			prefix := s[:pos]
			i := strings.LastIndex(prefix, "\x1b[")
			if i < 0 {
				return ""
			}
			return prefix[i:]
		}
		colors := map[string]string{
			"file":   sgrBefore(fileOut, "internal/theme/theme.go"),
			"cmd":    sgrBefore(cmdOut, "make check"),
			"symbol": sgrBefore(symOut, "TestArchFileSizeRatchet"),
			"issue":  sgrBefore(issueOut, "#108"),
			"err":    sgrBefore(errOut, "FAIL"),
		}
		for k, v := range colors {
			if v == "" {
				t.Fatalf("%s 主题 %s 未上色", th.Name, k)
			}
		}
		if colors["file"] == colors["cmd"] {
			t.Errorf("%s 主题文件与命令颜色不应相同: %s", th.Name, colors["file"])
		}
		if colors["file"] == colors["symbol"] || colors["cmd"] == colors["symbol"] {
			t.Errorf("%s 主题代码符号应与文件/命令区分: %+v", th.Name, colors)
		}
		if colors["issue"] == colors["file"] || colors["err"] == colors["cmd"] {
			t.Errorf("%s 主题议题/错误应与文件/命令区分: %+v", th.Name, colors)
		}
	}

	// plain 契约：无论何种分类，绝不输出颜色 SGR
	plain := Render("`internal/theme/theme.go` `make check` `#108` `FAIL` `PASS`", theme.Plain())
	if strings.Contains(plain, "\x1b[38") || strings.Contains(plain, "\x1b[3") {
		t.Fatalf("plain 主题不得输出颜色 SGR: %q", plain)
	}
}
