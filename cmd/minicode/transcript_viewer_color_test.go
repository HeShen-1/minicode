package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

const (
	testRed    = "\x1b[31m"
	testGreen  = "\x1b[32m"
	testReset  = "\x1b[0m"
	testAccent = "92;224;255" // Spectrum 的 Accent(SGR 里出现)
)

// coloredFixture 一条带主题色的工具行 + 一条带 diff 色的长明细:行本身比屏宽长。
func coloredFixture(t *testing.T, detail string) (*transcript, []toolBlockInfo, blockID) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	id := tr.addLine(testGreen+"  ✔ edit_file(main.go) → 已编辑 · 1ms"+testReset+
		"\x1b[2m ▸"+testReset, 80)
	tools := []toolBlockInfo{{ID: id, Name: "edit_file", Details: []string{detail}}}
	return tr, tools, id
}

// #69:查看器行保留原始 SGR——工具行的主题色、明细里的 diff / 语法色都原样在。
func TestBuildTranscriptRowsKeepsColor(t *testing.T) {
	detail := "\x1b[2m  └─ \x1b[0m" + testRed + "-helo" + testReset + " " + testGreen + "+hello" + testReset
	tr, tools, id := coloredFixture(t, detail)
	rows := buildTranscriptRows(tr, tools, map[blockID]bool{id: true}, 80)

	var header, body string
	for _, r := range rows {
		if strings.HasPrefix(r.text, "▾ ") {
			header = r.text
		} else if r.block == id {
			body += r.text + "\n"
		}
	}
	if !strings.Contains(header, testGreen) {
		t.Fatalf("工具行应保留主题色, got %q", header)
	}
	if strings.Count(header, "▸") != 0 || strings.Count(header, "▾") != 1 {
		t.Fatalf("主题自己的箭头仍要剥掉,只留查看器标记, got %q", header)
	}
	if !strings.Contains(body, testRed+"-helo") || !strings.Contains(body, testGreen+"+hello") {
		t.Fatalf("展开明细应保留 diff 增删色, got %q", body)
	}
	if tui.Strip(body) != "      └─ -helo +hello\n" {
		t.Fatalf("剥色后的明细文本不该变, got %q", tui.Strip(body))
	}
}

// #69:带色的长行按显示宽度折成多个物理行,每段开头重放 SGR、结尾复位;
// 帧的物理高度仍恰好等于屏高。
func TestColoredLongRowWrapsWithResetPerRow(t *testing.T) {
	withTheme(t, theme.Spectrum())
	// 32 个 x 的红字:明细可用宽 20-4=16,应折成 2 段。
	detail := testRed + strings.Repeat("x", 32) + testReset
	tr, tools, id := coloredFixture(t, detail)
	rows := buildTranscriptRows(tr, tools, map[blockID]bool{id: true}, 20)

	var body []string
	for _, r := range rows {
		if strings.HasPrefix(r.text, "    ") {
			body = append(body, r.text)
		}
	}
	if len(body) != 2 {
		t.Fatalf("32 列红字在 16 列可用宽下应折成 2 段, got %d: %q", len(body), body)
	}
	for i, row := range body {
		if !strings.HasPrefix(row, "    "+testRed) || !strings.HasSuffix(row, testReset) {
			t.Fatalf("第 %d 段应开头带色、结尾复位, got %q", i, row)
		}
		if w := uniseg.StringWidth(tui.Strip(row)); w != 20 {
			t.Fatalf("第 %d 段应占 20 列, got %d", i, w)
		}
	}

	st := &transcriptViewState{rows: rows, expanded: map[blockID]bool{}, cursor: -1}
	out := renderTranscriptView(st, 20, 10, theme.Spectrum(), "")
	if n := framePhysicalRows(out, 20); n != 10 {
		t.Fatalf("帧应恰好 10 行, got %d", n)
	}
	lines := strings.Split(out, "\n")
	legend := lines[len(lines)-1]
	if strings.Contains(tui.Strip(legend), "x") || strings.HasPrefix(legend, testRed) {
		t.Fatalf("正文颜色不该串进图例, got %q", legend)
	}
}

// #69:搜索按剥色文本匹配;命中高亮在带色行上可见,高亮结束后行自己的颜色
// 接着回来,不会把这一行的余下部分永久改色。
func TestSearchHighlightOnColoredRow(t *testing.T) {
	withTheme(t, theme.Spectrum())
	row := testRed + "needle " + testReset + testGreen + "tail" + testReset
	hi := highlightMatch(row, "needle", statusTheme)
	if tui.Strip(hi) != "needle tail" {
		t.Fatalf("高亮不改文本, got %q", hi)
	}
	if !strings.Contains(hi, testAccent) || !strings.Contains(hi, testRed) {
		t.Fatalf("命中应带 Accent 色,且命中前保留行色, got %q", hi)
	}
	if !strings.Contains(hi, testReset+testGreen+"tail") {
		t.Fatalf("命中之后应复位并恢复行自己的颜色, got %q", hi)
	}

	// 命中跨 SGR 边界:仍能在带色行上命中并高亮。
	span := testRed + "ne" + testReset + testGreen + "edle" + testReset + " tail"
	if hi := highlightMatch(span, "needle", statusTheme); !strings.Contains(hi, testAccent) || tui.Strip(hi) != "needle tail" {
		t.Fatalf("跨色命中应高亮, got %q", hi)
	}

	// 行里只有 ESC、查询命中在色段中间:整帧里命中行带 Accent,图例不带。
	st := &transcriptViewState{rows: []transcriptRow{{text: row, block: 1}}, expanded: map[blockID]bool{}, cursor: -1}
	st.search("needle")
	if len(st.hits) != 1 || st.hits[0] != 0 {
		t.Fatalf("带色行应能命中, got %v", st.hits)
	}
	st.cursor = -1 // 不选中:选中行以反色代替命中色
	out := renderTranscriptView(st, 80, 8, theme.Spectrum(), "")
	lines := strings.Split(out, "\n")
	var hit string
	for _, ln := range lines[1:] {
		if strings.Contains(ansi.Strip(ln), "needle") {
			hit = ln
		}
	}
	if !strings.Contains(hit, testAccent) {
		t.Fatalf("命中行应带高亮色, got %q", hit)
	}
	if !strings.HasSuffix(hit, testReset) {
		t.Fatalf("命中行应以复位收尾, got %q", hit)
	}
	for _, ln := range lines[:len(lines)-1] { // 图例的键帽色也是 Accent,不在断言范围
		if strings.Contains(ansi.Strip(ln), "needle") || strings.Contains(ansi.Strip(ln), "/ needle") {
			continue // 命中行本身;搜索行的键帽色也是 Accent,不在断言范围
		}
		if strings.Contains(ln, testAccent) {
			t.Fatalf("高亮不该泄到相邻行或图例, got %q", ln)
		}
	}
}

// #69:n/N 与锚点在带色行上照常:命中跳转循环、查询重设回到第一条。
func TestSearchNavigationOnColoredRows(t *testing.T) {
	withTheme(t, theme.Spectrum())
	detail := testRed + "needle one " + testReset + testGreen + strings.Repeat("y", 30) + testReset
	tr, tools, id := coloredFixture(t, detail)
	st := &transcriptViewState{expanded: map[blockID]bool{id: true}, cursor: id}
	rebuildTranscriptView(st, tr, tools, 20)
	st.search("needle")
	if len(st.hits) != 1 {
		t.Fatalf("应命中明细, got %v", st.hits)
	}
	anchor := st.anchor
	if anchor.block != id || !anchor.ok {
		t.Fatalf("锚点应记在命中块上, got %+v", anchor)
	}
	// 带色行上的 n:仍是一条命中,绕一圈回到原处。
	if !st.jumpHit(1) || st.hitIdx != 0 || st.anchor != anchor {
		t.Fatalf("n 应回到同一命中与锚点, idx=%d anchor=%+v", st.hitIdx, st.anchor)
	}
	// 两条命中(标题行也带色并命中)时 n 理解锚点的块内序号。
	tr2 := newTranscript(&bytes.Buffer{}, 2, 20)
	hid := tr2.addLine(testGreen+"  ✔ bash(needle.sh) → exit 0"+testReset, 80)
	tools2 := []toolBlockInfo{{ID: hid, Name: "run_command", Details: []string{testRed + "needle detail" + testReset}}}
	st2 := &transcriptViewState{expanded: map[blockID]bool{hid: true}, cursor: hid}
	rebuildTranscriptView(st2, tr2, tools2, 80)
	st2.search("needle")
	if len(st2.hits) != 2 {
		t.Fatalf("标题与明细各命中一条, got %v", st2.hits)
	}
	if !st2.jumpHit(1) || st2.hitIdx != 1 || !strings.Contains(tui.Strip(st2.rows[st2.hits[1]].text), "needle detail") {
		t.Fatalf("n 应跳到第二条命中, idx=%d", st2.hitIdx)
	}
	st2.search("needle")
	if st2.hitIdx != 0 {
		t.Fatalf("重新搜索应回到第一条, got %d", st2.hitIdx)
	}
}

// #69:[ 灌回与 v 导出只出剥色文本:行里有 SGR,出口一个 ESC 都不能有。
func TestDumpAndExportContainNoESC(t *testing.T) {
	tr, tools, id := coloredFixture(t, testRed+"-helo"+testReset)
	rows := buildTranscriptRows(tr, tools, map[blockID]bool{id: true}, 80)
	if !strings.Contains(strings.Join(rowTexts(rows), "\n"), "\x1b[") {
		t.Fatal("准备条件:查看器行应带 SGR")
	}
	for name, out := range map[string]string{
		"dump":   scrollbackDumpSeq(rows),
		"export": transcriptMarkdown(rows),
	} {
		if strings.ContainsRune(strings.TrimPrefix(out, "\x1b[r"), 0x1b) { // 前导的滚动区复位是 [ 的既有契约
			t.Fatalf("%s 不得含 ESC, got %q", name, out)
		}
	}
	if !strings.Contains(transcriptMarkdown(rows), "\n    -helo\n") {
		t.Fatalf("导出文本应完整, got %q", transcriptMarkdown(rows))
	}
}

// #69:选中块的第一行仍是反色强调,行内自己的颜色在反色之下保留,行尾复位。
func TestSelectedColoredRowStaysColored(t *testing.T) {
	withTheme(t, theme.Spectrum())
	st := &transcriptViewState{
		rows:     []transcriptRow{{text: testRed + "colored" + testReset, block: 1}},
		expanded: map[blockID]bool{},
		cursor:   1,
	}
	lines := strings.Split(renderTranscriptView(st, 40, 8, theme.Spectrum(), ""), "\n")
	if !strings.HasPrefix(lines[0], "\x1b[7") || !strings.Contains(lines[0], testRed) {
		t.Fatalf("选中行应反色且保留行色, got %q", lines[0])
	}
	if !strings.HasSuffix(lines[0], testReset) {
		t.Fatalf("选中行应以复位收尾, got %q", lines[0])
	}
	if strings.HasPrefix(lines[1], "\x1b[") && !strings.Contains(ansi.Strip(lines[1]), " ") {
		// 下一行是补的空行:不该带任何 SGR。
		t.Fatalf("选中反色不该泄到下一行, got %q", lines[1])
	}
}

// scanLinks 走一遍 s 里的 OSC:有没有没到终界的 OSC,以及 s 末尾是否还处在
// OSC 8 链接里(开链之后还没遇到闭链)。
func scanLinks(s string) (unterminated, open bool) {
	for i := 0; i < len(s); {
		if s[i] != 0x1b || i+1 >= len(s) || s[i+1] != ']' {
			i++
			continue
		}
		j := i + 2
		for j < len(s) && s[j] != 0x07 && !(s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\') {
			j++
		}
		if j >= len(s) {
			return true, open
		}
		if body := s[i+2 : j]; strings.HasPrefix(body, "8;") {
			uri := ""
			if k := strings.IndexByte(body[2:], ';'); k >= 0 {
				uri = body[2+k+1:]
			}
			open = uri != ""
		}
		if s[j] == 0x07 {
			i = j + 1
		} else {
			i = j + 2
		}
	}
	return false, open
}

// #69 评审:多 rune 字素(emoji+VS16、国旗、组合音符、ZWJ 序列)排在命中之前时,
// 高亮范围必须正好是命中本身,命中之后行自己的颜色照常恢复。以前按字素
// 前进下标,却按 rune 标记命中,高亮会落到命中右边一两个字上。
func TestSearchHighlightAfterMultiruneClusters(t *testing.T) {
	withTheme(t, theme.Spectrum())
	accent := styleOpen(lipgloss.NewStyle().Foreground(lipgloss.Color(statusTheme.Colors.Accent)))
	cases := []struct{ name, prefix string }{
		{"emoji+VS16", "⚠️ warn"},
		{"flag", "🇨🇳 flag"},
		{"combining", "e\u0301 combining"},
		{"ZWJ", "👨‍👩‍👧 family"},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		tr := newTranscript(&buf, 2, 20)
		hit := tr.addLine(testRed+c.prefix+" abc"+testReset+testGreen+"tail"+testReset, 80)
		tr.addLine("other", 80) // ↓ 的落点:命中行不再选中,才叠 Accent 高亮
		st := &transcriptViewState{expanded: map[blockID]bool{}, cursor: -1}
		rebuildTranscriptView(st, tr, nil, 80)
		st.search("abc")
		st.cursor = nextBlock(st.rows, st.cursor)
		if len(st.hits) != 1 || st.rows[st.hits[0]].block != hit {
			t.Fatalf("%s: 应命中带色行, got %v", c.name, st.hits)
		}
		var line string
		for _, ln := range strings.Split(renderTranscriptView(st, 80, 8, theme.Spectrum(), ""), "\n") {
			if strings.Contains(ansi.Strip(ln), "tail") {
				line = ln
			}
		}
		want := "▸ " + testRed + c.prefix + " " + accent + "abc" + testReset + testGreen + "tail" + testReset + testReset
		if line != want {
			t.Fatalf("%s: 高亮应正好落在命中上,命中后行色恢复\n got  %q\n want %q", c.name, line, want)
		}
	}
}

// #69 评审:工具行的 OSC 8 链接留在查看器行里。≤21 列时命中行会走截断路径,
// 截断点落进 OSC 会留下一段没有终界的 OSC——终端把它后面的整帧都当成 OSC
// 参数吞掉。截断之后链接也不能开着漏给后面的行。
func TestViewerFrameNarrowKeepsOSCClosed(t *testing.T) {
	withTheme(t, theme.Spectrum())
	setLinkContext(t.TempDir(), true)
	defer setLinkContext("", false)
	line := statusTheme.DecorateToolRow(statusTheme.RenderToolLine("read_file",
		linkToolInput(map[string]any{"path": "a/very/long/directory/name.go"}), "", false, time.Millisecond), false)
	if !strings.Contains(line, "\x1b]8;;") {
		t.Fatalf("准备条件:工具行应带 OSC 8 链接, got %q", line)
	}
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	id := tr.addLine(line, 80)
	tools := []toolBlockInfo{{ID: id, Name: "read_file"}} // 无明细:整行不带展开标记
	for _, width := range []int{20, 21} {
		st := &transcriptViewState{expanded: map[blockID]bool{}, cursor: -1}
		rebuildTranscriptView(st, tr, tools, width-2) // 与 runTranscriptViewer 同一口径
		st.search("read_file")
		frame := renderTranscriptView(st, width, 10, theme.Spectrum(), "")
		var hit string
		for _, ln := range strings.Split(frame, "\n") {
			if unterminated, open := scanLinks(ln); unterminated || open {
				t.Fatalf("%d 列:每个 OSC 都要到终界、链接不越过行尾, got %q", width, ln)
			}
			if text := ansi.Strip(ln); strings.Contains(text, "read_file") && !strings.Contains(text, "/ read_file") {
				hit = ln
			}
		}
		if !strings.Contains(ansi.Strip(hit), "…") {
			t.Fatalf("%d 列:准备条件:命中行应走截断路径, got %q", width, hit)
		}
		if n := framePhysicalRows(frame, width); n != 10 {
			t.Fatalf("%d 列:帧应恰好 10 行, got %d", width, n)
		}
	}
}

// #69:展开箭头可能紧跟在 OSC 8 闭链之后;剥箭头不能把闭链一起剥掉,否则
// 这一行之后的帧全都落在这个链接里。
func TestStripToolMarkKeepsLinkCloser(t *testing.T) {
	open, close8 := "\x1b]8;;file:///x/run.sh\x1b\\", "\x1b]8;;\x1b\\"
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	id := tr.addLine(testRed+"  ✔ bash("+open+"run.sh"+close8+testReset+"\x1b[2m ▸"+testReset, 80)
	tools := []toolBlockInfo{{ID: id, Name: "run_command", Details: []string{"out"}}}
	rows := buildTranscriptRows(tr, tools, nil, 80)
	want := "▸ " + testRed + "  ✔ bash(" + open + "run.sh" + close8 + testReset // 行尾那个复位随箭头一起被裁掉,行仍以 wrapDisplay 的复位收尾
	if len(rows) != 1 || rows[0].text != want {
		t.Fatalf("应只剥箭头、闭链留在原处, got %q", rowTexts(rows))
	}
}

// #69:链接跨折行边界时,每个物理行自成一对:上一行行尾闭链、下一行行首(缩进
// 之后)重放开链。查看器按行滚动、按行叠选中/命中标记,链接状态不能从一行
// 漏到另一行。
func TestWrappedLinkIsPairedPerRow(t *testing.T) {
	open, close8 := "\x1b]8;;file:///x/a.go\x1b\\", "\x1b]8;;\x1b\\"
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	id := tr.addLine(testRed+"  ✔ read_file("+open+"aaaaaaaa/bbbbbbbb.go"+close8+")"+testReset, 80)
	tools := []toolBlockInfo{{ID: id, Name: "read_file", Details: []string{open + "cccccccc/dddddddd.go" + close8}}}
	rows := buildTranscriptRows(tr, tools, map[blockID]bool{id: true}, 20)
	var header, detail []string
	for _, r := range rows {
		if strings.HasPrefix(r.text, "    ") {
			detail = append(detail, r.text)
		} else {
			header = append(header, r.text)
		}
	}
	plain := func(rs []string) string {
		var s string
		for _, r := range rs {
			s += tui.Strip(r)
		}
		return s
	}
	if len(header) != 2 || plain(header) != "▾   ✔ read_file(aaaaaaaa/bbbbbbbb.go)" {
		t.Fatalf("工具行应折成两段且文本不变, got %q", header)
	}
	if len(detail) != 2 || plain(detail) != "    cccccccc/ddddddd    d.go" { // 缩进每个物理行都有
		t.Fatalf("明细应折成两段且文本不变, got %q", detail)
	}
	for _, r := range rows {
		if unterminated, open := scanLinks(r.text); unterminated || open {
			t.Fatalf("每个物理行的链接都应闭合, got %q", r.text)
		}
	}
	if !strings.Contains(header[0], open) || !strings.HasSuffix(header[0], close8) || !strings.HasPrefix(header[1], open) {
		t.Fatalf("工具行:首段行尾闭链、续段行首重放开链, got %q", header)
	}
	if !strings.HasSuffix(detail[0], close8) || !strings.HasPrefix(detail[1], "    "+open) {
		t.Fatalf("明细:首段行尾闭链、续段缩进之后重放开链, got %q", detail)
	}
}
