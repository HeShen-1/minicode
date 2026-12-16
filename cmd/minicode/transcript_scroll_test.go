package main

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/charmbracelet/x/ansi"
)

// cursorRows 抽出输出里所有绝对定位的行号,用来断言「footer 画到了哪」。
func cursorRows(s string) []int {
	re := regexp.MustCompile(`\x1b\[(\d+);\d+H`)
	var rows []int
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		var r int
		fmt.Sscan(m[1], &r)
		rows = append(rows, r)
	}
	return rows
}

// 回归(#58):思考框 + 状态行 + 提示同时出现时,footer 超出预留 9 行,
// status/hint 被写到滚动区里,下一次输出一来就把它们滚走、盖在内容上。
func TestAltTallFooterStaysOutOfScrollRegion(t *testing.T) {
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.trans = newTranscript(&buf, b.alt.regionTop(), b.alt.regionBottom())
	b.vis = 7

	b.SetStatusText("tokens 12k")
	b.SetHint("再按一次 Ctrl-C 退出")
	b.DrawPrompt(theme.Eclipse(), strings.Repeat("一\n", 6)+"七")

	for _, r := range cursorRows(buf.String()) {
		if r <= b.alt.regionBottom() {
			t.Fatalf("footer 画进了滚动区(第 %d 行 ≤ bottom %d):%q", r, b.alt.regionBottom(), ansi.Strip(buf.String()))
		}
	}
}

// 回归(#58):回看中(转量 offset>0)思考块结束,残留在屏上的「思考中」行没被清,
// 而且思考块仍在回看内容里。
func TestAltBusyStopWhileScrolledBackClearsStaleRow(t *testing.T) {
	var buf bytes.Buffer
	trans := newTranscript(&buf, 2, 21)
	for i := 0; i < 30; i++ {
		trans.addLine(fmt.Sprintf("行 %02d", i), 0)
	}
	buf.Reset()
	trans.scrollBy(1)
	buf.Reset()

	sp := newAltBusySpinner(trans)
	sp.Start()
	buf.Reset()
	sp.Stop()

	got := buf.String()
	if strings.Contains(got, "思考中") || strings.Contains(got, "思考中…") {
		t.Fatalf("Stop 后不该再把「思考中」写上屏:%q", ansi.Strip(got))
	}
	if len(trans.blocks) != 30 {
		t.Fatalf("思考块应从 transcript 删除,剩 %d 块", len(trans.blocks))
	}
	if flat := trans.flatRowsLocked(80); len(flat) > 30 && strings.Contains(strings.Join(flat, "\n"), "思考中") {
		t.Fatalf("回看内容里不该残留思考块:%q", flat[len(flat)-3:])
	}
}
