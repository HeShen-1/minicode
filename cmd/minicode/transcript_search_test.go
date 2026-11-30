// transcript_search_test.go — 全场查看器的搜索命中同步(#43;#65 复核)。
//
// 展开/收起会整体替换行表:这些测试盯着「命中、当前命中、选中块、视口」
// 四者在重建之后是否仍然指向同一处。
package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// toolFixture 往 transcript 里落一条工具行,details 是它展开后的明细。
func toolFixture(tr *transcript, name string, details ...string) toolBlockInfo {
	id := tr.addLine("  ✔ "+name+" → done ▸", 80)
	return toolBlockInfo{ID: id, Name: "run_command", Details: details}
}

// numberedDetails 生成 count 行明细,第 at 行(从 1 数)换成 mark。
func numberedDetails(count, at int, mark string) []string {
	details := make([]string, count)
	for i := range details {
		details[i] = fmt.Sprintf("     line %02d", i+1)
	}
	if at > 0 {
		details[at-1] = "     " + mark
	}
	return details
}

// toggle 模拟事件循环里的 Enter/Space:翻转选中块的展开态并重建行表。
func toggle(st *transcriptViewState, tr *transcript, tools []toolBlockInfo) {
	st.expanded[st.cursor] = !st.expanded[st.cursor]
	rebuildTranscriptView(st, tr, tools, 80)
}

// openFixture 铺行表:blocks 里列出的块初始为展开态,选中 cursor。
func openFixture(tr *transcript, tools []toolBlockInfo, cursor blockID, open ...blockID) *transcriptViewState {
	st := &transcriptViewState{expanded: map[blockID]bool{}, cursor: cursor}
	for _, id := range open {
		st.expanded[id] = true
	}
	rebuildTranscriptView(st, tr, tools, 80)
	return st
}

func currentHitText(st *transcriptViewState) string {
	if st.hitIdx < 0 || st.hitIdx >= len(st.hits) || st.hits[st.hitIdx] >= len(st.rows) {
		return "<no current hit>"
	}
	return st.rows[st.hits[st.hitIdx]].text
}

func TestSearchTranscriptRowsAndHighlight(t *testing.T) {
	rows := []transcriptRow{
		{text: "Hello World"},
		{text: "你好 世界"},
		{text: "hello again"},
	}
	hits := searchTranscriptRows(rows, "HELLO")
	if len(hits) != 2 || hits[0] != 0 || hits[1] != 2 {
		t.Fatalf("大小写不敏感命中, got %v", hits)
	}
	if got := searchTranscriptRows(rows, "世界"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("中文命中, got %v", got)
	}

	withTheme(t, theme.Spectrum())
	hi := highlightMatch("say hello now", "hello", statusTheme)
	if !strings.Contains(hi, "92;224;255") || tui.Strip(hi) != "say hello now" {
		t.Fatalf("命中应 Accent 高亮且文本不变, got %q", hi)
	}
}

// #65 复核:展开多行明细搜索靠后行,接受查询后收起该块,旧命中行号必须
// 随 st.rows 一起作废——n/N 不能越界(修复前这里 panic),也不能把焦点放到
// 错误的块;重新展开后命中恢复,并回到原来那一条。
func TestTranscriptSearchHitsFollowCollapseAndExpand(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	id := tr.addLine("  ✔ bash(./out) → exit 0 · 1ms ▸", 80)
	tools := []toolBlockInfo{{ID: id, Name: "run_command", Details: numberedDetails(40, 36, "needle here")}}
	st := openFixture(tr, tools, id, id)
	st.search("needle")
	if len(st.hits) != 1 || !strings.Contains(currentHitText(st), "needle") {
		t.Fatalf("展开态应命中靠后明细, got hits=%v %q", st.hits, currentHitText(st))
	}
	header := rowOfBlock(st.rows, id)
	if st.offset <= header {
		t.Fatalf("准备条件:命中在明细深处,标题行应在视口上方, offset=%d header=%d", st.offset, header)
	}

	// 收起:唯一命中随明细消失。旧实现仍拿旧行号,n/N 会越界。
	toggle(st, tr, tools)
	if len(st.hits) != 0 {
		t.Fatalf("明细收起后命中应清空, got %v", st.hits)
	}
	if st.jumpHit(1) {
		t.Fatal("无命中时 n 应无操作")
	}
	if st.cursor != id || st.offset != header {
		t.Fatalf("收起后选中块应留在视口顶部: cursor=%v offset=%d header=%d", st.cursor, st.offset, header)
	}
	out := renderTranscriptView(st, 80, 24, theme.Plain(), "") // 不得因陈旧 hits 越界
	if !strings.Contains(out, "(无匹配)") || strings.Contains(out, "(1/1)") {
		t.Fatalf("命中随折叠消失后搜索行应如实显示无匹配, got %q", out)
	}

	// 重新展开:命中应恢复,n/N 继续可用,视口回到命中行(还原收起前的画面)。
	toggle(st, tr, tools)
	if len(st.hits) != 1 || !strings.Contains(currentHitText(st), "needle") {
		t.Fatalf("重新展开后命中应恢复, got hits=%v %q", st.hits, currentHitText(st))
	}
	if st.offset != st.hits[0] {
		t.Fatalf("重新展开后视口应回到命中行, offset=%d hit=%v", st.offset, st.hits)
	}
	if !st.jumpHit(1) || !st.jumpHit(-1) {
		t.Fatal("重新展开后 n/N 应可用")
	}
}

// #65 复核:收起只抹掉一部分命中时,剩余命中仍可 n/N,且不会访问旧行号。
func TestTranscriptSearchHitsSurvivePartialCollapse(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	first := tr.addLine("  ✔ bash(./a) → exit 0 ▸", 80)
	second := tr.addLine("  ✔ bash(./b) → exit 0 ▸", 80)
	tools := []toolBlockInfo{
		{ID: first, Name: "run_command", Details: numberedDetails(30, 26, "needle one")},
		{ID: second, Name: "run_command", Details: []string{"     needle two"}},
	}
	st := openFixture(tr, tools, first, first, second)
	st.search("needle")
	if len(st.hits) != 2 || st.hitIdx != 0 || st.rows[st.hits[0]].block != first {
		t.Fatalf("应命中两条明细,当前在第一条, got %v idx=%d", st.hits, st.hitIdx)
	}

	toggle(st, tr, tools) // 收起 first
	if len(st.hits) != 1 || st.rows[st.hits[0]].block != second {
		t.Fatalf("收起一块后应剩另一条命中, got %v", st.hits)
	}
	if st.cursor != first {
		t.Fatalf("焦点不该被替身命中拽走: cursor=%v", st.cursor)
	}
	if !st.jumpHit(1) {
		t.Fatal("剩余命中应可 n/N")
	}
	if st.cursor != second || st.offset != st.hits[st.hitIdx] || !strings.Contains(currentHitText(st), "needle two") {
		t.Fatalf("n 应落到仍可见的命中块: cursor=%v offset=%d %q", st.cursor, st.offset, currentHitText(st))
	}
	_ = renderTranscriptView(st, 80, 24, theme.Plain(), "")
}

// 陈旧行号兜底:即使外部塞进越界 hits,jumpHit 也应先重算而不是 panic。
func TestTranscriptJumpHitResyncsStaleIndex(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	id := tr.addLine("  ✔ grep(x) → hit ▸", 80)
	tools := []toolBlockInfo{{ID: id, Details: []string{"     needle"}}}
	st := openFixture(tr, tools, id, id)
	st.query = "needle"
	st.hits, st.hitIdx = []int{9999}, 0 // 重建前的旧行号
	if !st.jumpHit(1) {
		t.Fatal("越界命中应重算后继续")
	}
	if st.hits[st.hitIdx] >= len(st.rows) || !strings.Contains(currentHitText(st), "needle") {
		t.Fatalf("重算后仍是越界/错误的行: %v %q", st.hits, currentHitText(st))
	}
}

// 同一块里有多条命中时,「块 + 块内序号」才是命中的身份:翻动别的块、把
// 这一块收起再展开,当前命中都停在原来那一条,不会悄悄退回块内第一条。
func TestTranscriptSearchHitKeepsRankWithinBlock(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	a := toolFixture(tr, "bash(a)", "     needle 1", "     needle 2", "     needle 3")
	b := toolFixture(tr, "bash(b)", "     beta")
	tools := []toolBlockInfo{a, b}
	st := openFixture(tr, tools, a.ID, a.ID)
	st.search("needle")
	st.jumpHit(1)
	st.jumpHit(1)
	if st.hitIdx != 2 || !strings.Contains(currentHitText(st), "needle 3") {
		t.Fatalf("准备条件:当前命中应是第 3 条, got idx=%d %q", st.hitIdx, currentHitText(st))
	}

	st.cursor = b.ID
	toggle(st, tr, tools) // 展开另一块
	if st.hitIdx != 2 || st.rows[st.hits[2]].block != a.ID {
		t.Fatalf("翻动别的块不该改变当前命中, got idx=%d hits=%v", st.hitIdx, st.hits)
	}

	st.cursor = a.ID
	toggle(st, tr, tools) // 收起命中所在的块
	if len(st.hits) != 0 || st.jumpHit(1) {
		t.Fatalf("命中应随明细清空,n 无操作, got %v", st.hits)
	}
	toggle(st, tr, tools) // 重新展开
	if st.hitIdx != 2 || st.offset != st.hits[2] {
		t.Fatalf("重新展开应回到第 3 条而不是第 1 条, got idx=%d of %d offset=%d hit=%v",
			st.hitIdx, len(st.hits), st.offset, st.hits)
	}

	// 标题行自己也命中(块内第 1 条):收起后当前命中落在标题行,再展开仍回到
	// 原来那条明细。
	withHeader := toolFixture(tr, "bash(needle.sh)", "     needle 1", "     needle 2", "     needle 3")
	st = openFixture(tr, []toolBlockInfo{withHeader}, withHeader.ID, withHeader.ID)
	st.search("needle")
	st.jumpHit(1)
	st.jumpHit(1) // 标题行 → needle 1 → needle 2
	if st.hitIdx != 2 || !strings.Contains(currentHitText(st), "needle 2") {
		t.Fatalf("准备条件:当前命中应是 needle 2, got idx=%d %q", st.hitIdx, currentHitText(st))
	}
	toggle(st, tr, []toolBlockInfo{withHeader})
	if len(st.hits) != 1 || !strings.Contains(currentHitText(st), "bash(needle.sh)") {
		t.Fatalf("收起后当前命中应是标题行, got %v %q", st.hits, currentHitText(st))
	}
	if st.offset != rowOfBlock(st.rows, withHeader.ID) {
		t.Fatalf("替身命中在被收起的块里,视口应停在标题行, offset=%d", st.offset)
	}
	toggle(st, tr, []toolBlockInfo{withHeader})
	if st.hitIdx != 2 || !strings.Contains(currentHitText(st), "needle 2") {
		t.Fatalf("重新展开应回到 needle 2, got idx=%d %q", st.hitIdx, currentHitText(st))
	}

	st.search("needle") // 查询词重设:锚点作废,从第一条开始
	if st.hitIdx != 0 {
		t.Fatalf("重新搜索应回到第一条命中, got idx=%d", st.hitIdx)
	}
}

// 查询命中在 A 的明细深处,用户却移到 B 并展开/收起 B:视口必须留在用户
// 操作的块上,不能被拽回别处的命中;n 才回到命中。
func TestTranscriptToggleKeepsViewportOnActedBlock(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	a := toolFixture(tr, "bash(a)", numberedDetails(30, 26, "needle here")...)
	b := toolFixture(tr, "bash(b)", "     beta 1", "     beta 2", "     beta 3")
	tools := []toolBlockInfo{a, b}
	st := openFixture(tr, tools, a.ID, a.ID)
	st.search("needle")

	st.cursor = nextBlock(st.rows, st.cursor) // ↓:B 的标题行落到视口顶部
	st.offset = rowOfBlock(st.rows, st.cursor)
	if st.cursor != b.ID {
		t.Fatalf("准备条件:应选中 B, got %v", st.cursor)
	}
	toggle(st, tr, tools) // 展开 B
	if st.offset != rowOfBlock(st.rows, b.ID) {
		t.Fatalf("展开 B 后视口被拽回 A 的命中: offset=%d, B 标题行=%d", st.offset, rowOfBlock(st.rows, b.ID))
	}
	if st.cursor != b.ID || len(st.hits) != 1 || st.rows[st.hits[0]].block != a.ID {
		t.Fatalf("命中应原样留在 A: cursor=%v hits=%v", st.cursor, st.hits)
	}
	toggle(st, tr, tools) // 收起 B
	if st.offset != rowOfBlock(st.rows, b.ID) {
		t.Fatalf("收起 B 后视口应留在 B: offset=%d", st.offset)
	}
	if !st.jumpHit(1) || st.cursor != a.ID || st.offset != st.hits[st.hitIdx] {
		t.Fatalf("n 应回到命中所在的块和行: cursor=%v offset=%d hits=%v", st.cursor, st.offset, st.hits)
	}
}

// 长 transcript 里命中在明细深处:收起这个块后明细没了,选中块不能跟着
// 滑出屏幕上方;标题行本来就在视口顶部时视口不动。
func TestTranscriptCollapseKeepsSelectedRowOnScreen(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	tool := toolFixture(tr, "bash(out)", numberedDetails(40, 26, "needle here")...)
	for i := 0; i < 80; i++ {
		tr.writeLines([]string{fmt.Sprintf("trailer %02d", i)})
	}
	tools := []toolBlockInfo{tool}
	st := openFixture(tr, tools, tool.ID, tool.ID)
	st.search("needle")
	header := rowOfBlock(st.rows, tool.ID)
	if st.offset <= header || len(st.rows)-st.offset < 60 {
		t.Fatalf("准备条件:命中在明细深处且后面还有长正文, offset=%d header=%d rows=%d",
			st.offset, header, len(st.rows))
	}

	toggle(st, tr, tools)
	if len(st.hits) != 0 {
		t.Fatalf("命中应随明细清空, got %v", st.hits)
	}
	if st.offset != header {
		t.Fatalf("收起后选中块滑出屏幕: offset=%d, 标题行=%d", st.offset, header)
	}

	// 没有查询时同样成立:选中块在视口上方被收起,视口回到它的标题行。
	st.search("")
	st.expanded[tool.ID] = true
	rebuildTranscriptView(st, tr, tools, 80)
	st.offset = header + 30 // 用户往下翻,选中块在视口上方
	toggle(st, tr, tools)
	if st.offset != header {
		t.Fatalf("无查询时收起也应把选中块带回屏幕: offset=%d header=%d", st.offset, header)
	}

	// 标题行在视口顶部(↓ 刚停在这里)时展开:视口不动,明细长在下面。
	st.offset = header
	toggle(st, tr, tools)
	if st.offset != header {
		t.Fatalf("标题行在顶部时展开不该移动视口: offset=%d", st.offset)
	}
}
