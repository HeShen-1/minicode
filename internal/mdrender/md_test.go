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

	sp := theme.Spectrum()
	out = Render("# H1\n\n## H2\n\n`code`", sp)
	if !strings.Contains(out, "\x1b[1;") { // 加粗属性与颜色合并成单个 SGR
		t.Fatalf("主题色板下标题加粗, got %q", out)
	}
	if !strings.Contains(out, "38;2;159;138;255mH1") { // H1 走 accent(与加粗合并成单个 SGR)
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
