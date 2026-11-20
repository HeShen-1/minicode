package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// @ 解析:词首、路径、#L 行段、多个引用(#44A)。
func TestParseAtRefs(t *testing.T) {
	text := "看 @internal/a.go 和 @docs/readme.md#L20-45 还有 x@y(非词首)"
	refs := parseAtRefs(text)
	if len(refs) != 2 {
		t.Fatalf("应有 2 个引用, got %+v", refs)
	}
	if refs[0].Path != "internal/a.go" || refs[0].HasRange {
		t.Fatalf("首个引用, got %+v", refs[0])
	}
	if refs[1].Path != "docs/readme.md" || !refs[1].HasRange || refs[1].From != 20 || refs[1].To != 45 {
		t.Fatalf("行段引用, got %+v", refs[1])
	}
	// 行段反向写法归一。
	r := parseAtRefs("@x.go#L45-20")
	if len(r) != 1 || r[0].From != 20 || r[0].To != 45 {
		t.Fatalf("反向行段应归一, got %+v", r)
	}
}

// fuzzy 过滤:子序列 + basename 前缀加权,最多 50 条(#44A)。
func TestFuzzyFileMatches(t *testing.T) {
	files := []string{
		"internal/agent/agent.go",
		"internal/llm/anthropic.go",
		"internal/agent/agent_test.go",
		"README.md",
	}
	got := fuzzyFileMatches(files, "ag", 50)
	if len(got) == 0 || !strings.Contains(got[0], "agent") {
		t.Fatalf("ag 应命中 agent 文件, got %v", got)
	}
	if got := fuzzyFileMatches(files, "anth", 50); len(got) != 1 || got[0] != "internal/llm/anthropic.go" {
		t.Fatalf("anth 应唯一命中, got %v", got)
	}
	if got := fuzzyFileMatches(files, "", 2); len(got) != 2 {
		t.Fatalf("limit 生效, got %v", got)
	}
	if got := fuzzyFileMatches(files, "zzz", 50); len(got) != 0 {
		t.Fatalf("无命中, got %v", got)
	}
}

// 中文查询按 rune 匹配(评审修复:此前按字节取查询串,中文永不命中)。
func TestFuzzyCJKQuery(t *testing.T) {
	files := []string{
		"internal/agent/agent.go",
		"docs/架构设计.md",
		"docs/会议记录.md",
	}
	got := fuzzyFileMatches(files, "架构", 50)
	if len(got) != 1 || got[0] != "docs/架构设计.md" {
		t.Fatalf("中文查询应命中, got %v", got)
	}
	if got := fuzzyFileMatches(files, "AG", 50); len(got) == 0 {
		t.Fatalf("查询应大小写不敏感, got %v", got)
	}
}

// @ 展开:原文保留 + 附件(路径/内容/行段),附件 ≤ maxBytes,全文可 jq 读(#44A)。
func TestExpandAtMessage(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "big.txt")
	content := "L1\nL2\nL3\nL4\nL5"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	msg, atts := expandAtMessage("请看 @big.txt#L2-4", base, 32768)
	if len(atts) != 1 || atts[0].Content != "L2\nL3\nL4" || atts[0].Total != len(content) {
		t.Fatalf("行段裁剪, got %+v", atts)
	}
	if !strings.Contains(msg, "请看 @big.txt#L2-4") || !strings.Contains(msg, "<附件 big.txt#L2-4>") ||
		!strings.Contains(msg, "L2\nL3\nL4") {
		t.Fatalf("展开消息应含原文与附件, got %q", msg)
	}

	// 截断:头部保留 + 标注。
	msg, atts = expandAtMessage("@big.txt", base, 5)
	if len(atts) != 1 || !atts[0].Truncated || atts[0].Content != "L1\nL2" {
		t.Fatalf("截断, got %+v", atts)
	}
	if !strings.Contains(msg, "已截断") {
		t.Fatalf("截断应有标注, got %q", msg)
	}

	// 文件不存在:路径原样留给模型,无附件。
	msg, atts = expandAtMessage("@missing.go", base, 32768)
	if len(atts) != 0 || msg != "@missing.go" {
		t.Fatalf("缺文件应原样, got msg=%q atts=%+v", msg, atts)
	}

	// 无 @:逐字节不变(管道评测口径)。
	plain := "普通问题,没有引用"
	if msg, atts := expandAtMessage(plain, base, 32768); msg != plain || len(atts) != 0 {
		t.Fatal("无 @ 输入必须逐字节不变")
	}
}

func TestCropLinesAndRange(t *testing.T) {
	if got := cropLines("a\nb\nc\nd\ne", 2, 4); got != "b\nc\nd" {
		t.Fatalf("crop, got %q", got)
	}
	if got := cropLines("a\nb", 5, 9); got != "" {
		t.Fatalf("越界应空, got %q", got)
	}
	if from, to, ok := parseLineRange("20"); !ok || from != 20 || to != 20 {
		t.Fatalf("单行段, got %d %d %v", from, to, ok)
	}
	if from, to, ok := parseLineRange("l3-7"); !ok || from != 3 || to != 7 {
		t.Fatalf("小写 l, got %d %d %v", from, to, ok)
	}
}

func TestCompleteAt(t *testing.T) {
	files := []string{"internal/agent/agent.go", "internal/agent/tracker.go"}
	buf, cur := "看看 @internal/ag", len([]rune("看看 @internal/ag"))
	got, ok := completeAt(buf, cur, files)
	if !ok || !strings.Contains(got, "@internal/agent/") {
		t.Fatalf("应补到公共前缀, got %q ok=%v", got, ok)
	}
	if got, ok := completeAt("普通文本", 4, files); ok {
		t.Fatalf("非 @ 上下文不该补全, got %q", got)
	}
}

func TestAtMenuQuery(t *testing.T) {
	if q, ok := atMenuQuery("hi @internal/ag", len([]rune("hi @internal/ag"))); !ok || q != "internal/ag" {
		t.Fatalf("got %q ok=%v", q, ok)
	}
	if _, ok := atMenuQuery("x@y", 3); ok {
		t.Fatal("非词首 @ 不该开菜单")
	}
}

// 截断顺序(评审 P1):先裁行段再截断 —— 超限文件上 @big#L90-92
// 取的仍是原文件的第 90-92 行,不是截断头的第 90-92 行。
func TestExpandAtRangeOnBigFile(t *testing.T) {
	base := t.TempDir()
	var w strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&w, "第%d行\n", i)
	}
	if err := os.WriteFile(filepath.Join(base, "big.log"), []byte(w.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	_, atts := expandAtMessage("@big.log#L90-92", base, 32768)
	if len(atts) != 1 || atts[0].Content != "第90行\n第91行\n第92行" || atts[0].Truncated {
		t.Fatalf("不超限时行段应完整, got %+v", atts)
	}
	msg, atts := expandAtMessage("@big.log#L90-92", base, 24) // 24 字节装不下三行中文
	if len(atts) != 1 || !atts[0].Truncated {
		t.Fatalf("超限应标注截断, got %+v", atts)
	}
	if !strings.HasPrefix(atts[0].Content, "第90行") {
		t.Fatalf("截断也必须从行段首行开始, got %q", atts[0].Content)
	}
	if strings.Contains(msg, "\uFFFD") {
		t.Fatalf("截断不得劈开 UTF-8, got %q", atts[0].Content)
	}
}

func TestTruncateRunesCJK(t *testing.T) {
	if got := truncateRunes("你好世界", 7); got != "你好" {
		t.Fatalf("7 字节应回退到整 rune 边界, got %q", got)
	}
	if got := truncateRunes("abc", 2); got != "ab" {
		t.Fatalf("ASCII 截断, got %q", got)
	}
	if got := truncateRunes("你好", 2); got != "" {
		t.Fatalf("装不下一个 rune 应为空, got %q", got)
	}
	if got := truncateRunes("你好", 100); got != "你好" {
		t.Fatalf("超长上限应全保留, got %q", got)
	}
}

// 沙箱判界(#44A 评审 P0):@ 引用不得读沙箱根外的文件。
// 绝对路径、../ 逃逸、圈内 symlink 指向圈外,一律视为不可读 → 路径原样留给模型。
func TestExpandAtSandboxEscape(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "in.txt"), []byte("圈内"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.env")
	if err := os.WriteFile(outside, []byte("KEY=x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link.env")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("平台不支持 symlink: %v", err)
	}

	for _, ref := range []string{"@" + outside, "@../in.txt", "@/etc/passwd", "@link.env"} {
		msg, atts := expandAtMessage("看 "+ref, base, 32768)
		if len(atts) != 0 || !strings.Contains(msg, ref) {
			t.Fatalf("%s 越界引用应原样留给模型, got msg=%q atts=%d", ref, msg, len(atts))
		}
		if strings.Contains(msg, "KEY=x") || strings.Contains(msg, "圈内") {
			t.Fatalf("%s 不应带出任何文件内容, got %q", ref, msg)
		}
	}
}

func TestScanFileIndexSkipsNoise(t *testing.T) {
	base := t.TempDir()
	os.MkdirAll(filepath.Join(base, ".git"), 0o755)
	os.MkdirAll(filepath.Join(base, "node_modules"), 0o755)
	os.WriteFile(filepath.Join(base, ".git", "config"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(base, "node_modules", "a.js"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(base, "keep.go"), []byte("x"), 0o644)
	got := scanFileIndex(base, 100)
	if !reflect.DeepEqual(got, []string{"keep.go"}) {
		t.Fatalf("应跳过 .git/node_modules, got %v", got)
	}
}
