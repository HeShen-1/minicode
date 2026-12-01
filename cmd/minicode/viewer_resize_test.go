// viewer_resize_test.go — 终端改窗时全屏查看器跟随(#65)。
//
// 场景:空闲时开 Ctrl+O 历史查看器,把 80×24 缩到小窗再恢复,期间不按任何
// 键;查看器(以及其中按 d 打开的全屏 diff)要按新尺寸重画,选中 / 查询 /
// 展开状态保留。改窗通知由查看器消费,信号通道和终端尺寸都用测试缝模拟。
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// newResizeAwareSrc 行源接上假的改窗通知(容量 1,同 watchResize)与钉住的
// 终端尺寸;返回的通道用来投递通知。
func newResizeAwareSrc(t *testing.T, width, height int) (*lineSource, chan struct{}) {
	t.Helper()
	src := newDispatchSrc()
	t.Cleanup(src.SetFixedSize(width, height))
	notify := make(chan struct{}, 1)
	src.rz = &resizer{ch: notify}
	return src, notify
}

// resizeTo 模拟一次终端缩窗:尺寸先变,通知后到(真实路径是 SIGWINCH 合并后
// 才投递)。
func resizeTo(src *lineSource, notify chan<- struct{}, width, height int) {
	src.fixedW.Store(int32(width))
	src.fixedH.Store(int32(height))
	select {
	case notify <- struct{}{}:
	default:
	}
}

// lastFrame 从原始输出里取最后一帧(viewerFrame 以清屏归位开头),还原成
// 按行分开的纯文本;tui.Strip 会把行分隔的 CSI 一并剥掉,所以要先切帧再剥。
func lastFrame(raw string) string {
	const clear = "\x1b[H\x1b[2J"
	if i := strings.LastIndex(raw, clear); i >= 0 {
		raw = raw[i+len(clear):]
	}
	return tui.Strip(strings.ReplaceAll(raw, "\x1b[E", "\n"))
}

// waitUntil 轮询到条件成立;超时用 msg 报告当时的最后一帧。
func waitUntil(t *testing.T, msg string, out func() string, cond func(string) bool) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s := out()
		if cond(s) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s, got %q", msg, lastFrame(s))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 纯函数:改窗重铺后选中块、查询、当前命中与视口顶部都留在原处,行按新宽
// 重折。
func TestReflowTranscriptViewKeepsStateAndViewport(t *testing.T) {
	var buf bytes.Buffer
	tr := newTranscript(&buf, 2, 20)
	tr.writeLines([]string{strings.Repeat("长", 60)}) // 120 列:78 列 2 行,38 列 4 行
	tool := toolFixture(tr, "bash(out)", numberedDetails(40, 26, "needle here")...)
	tools := []toolBlockInfo{tool}
	textBlock := -1
	{
		rows := buildTranscriptRows(tr, tools, nil, 78)
		textBlock = int(rows[0].block)
		if n := blockRowCount(rows, rows[0].block); n != 2 {
			t.Fatalf("准备条件:长正文在 78 列下应折成 2 行, got %d", n)
		}
	}

	st := openFixture(tr, tools, tool.ID, tool.ID)
	st.search("needle")
	if top := st.rows[st.offset].text; !strings.Contains(top, "needle") {
		t.Fatalf("准备条件:视口顶部应是命中行, got %q", top)
	}
	wantTop, cursor, hits := st.rows[st.offset].text, st.cursor, len(st.hits)

	for _, width := range []int{40, 120, 78} {
		reflowTranscriptView(st, tr, tools, width)
		if st.cursor != cursor || !st.expanded[tool.ID] || st.query != "needle" {
			t.Fatalf("宽 %d: 选中块/展开态/查询词应保留, cursor=%v expanded=%v query=%q",
				width, st.cursor, st.expanded[tool.ID], st.query)
		}
		if len(st.hits) != hits || currentHitText(st) != wantTop || st.rows[st.offset].text != wantTop {
			t.Fatalf("宽 %d: 当前命中与视口顶部应留在原处, hits=%v top=%q", width, st.hits, st.rows[st.offset].text)
		}
	}

	// 顶部落在会被折行的普通块里:锚定「块 + 块内行序」,行数变了也指同一块。
	st = openFixture(tr, tools, tool.ID)
	st.offset = 1
	rows := buildTranscriptRows(tr, tools, st.expanded, 40)
	if n := blockRowCount(rows, blockID(textBlock)); n != 3 {
		t.Fatalf("准备条件:长正文在 40 列下应折成 3 行, got %d", n)
	}
	reflowTranscriptView(st, tr, tools, 40)
	if st.offset != 1 || st.rows[st.offset].block != blockID(textBlock) {
		t.Fatalf("重折后视口顶部应仍是正文块的第 2 行, offset=%d block=%v", st.offset, st.rows[st.offset].block)
	}
	// 放大后该块只剩 1 行:行序夹到最后一句,仍是同一块。
	reflowTranscriptView(st, tr, tools, 120)
	if n := blockRowCount(st.rows, blockID(textBlock)); st.offset >= n || st.rows[st.offset].block != blockID(textBlock) {
		t.Fatalf("放大后顶部应夹在正文块内, offset=%d rows=%d", st.offset, n)
	}
}

func blockRowCount(rows []transcriptRow, id blockID) int {
	n := 0
	for _, r := range rows {
		if r.block == id {
			n++
		}
	}
	return n
}

// 整条链路:查看器开着时缩窗再恢复,不发任何按键;帧跟着尺寸走,搜索与
// 展开状态保留,按键照常可用。嵌套的全屏 diff 同样跟随,退出 diff 后查看器
// 也按当前尺寸重画(那次通知是 diff 消费的)。
func TestTranscriptViewerFollowsResizeWithoutKeys(t *testing.T) {
	th := theme.Spectrum()
	withTheme(t, th)
	base := t.TempDir()
	old := "var value = 1 // " + strings.Repeat("长", 50) + "\n" +
		strings.Repeat("// context\n", 5) + "// end of file\n"
	if err := os.WriteFile(filepath.Join(base, "a.go"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	scr := newScreenProfile(&buf, colorprofile.TrueColor)
	src, notify := newResizeAwareSrc(t, 80, 24)
	tr := newTranscript(scr.writer(), 2, 21)
	tv := newToolView(tr, src.Width, base)
	write := map[string]any{"path": "a.go", "content": strings.Replace(old, " = 1", " = 2", 1)}
	tv.Start("write_file", write)
	tv.Finish("write_file", write, "已写入", false, time.Millisecond)
	grep := map[string]any{"pattern": "x"}
	tv.Start("grep", grep)
	tv.Output("grep", "hit 1\nhit 2\nhit 3\nhit 4\nhit 5")
	tv.Finish("grep", grep, "hit 1", false, time.Millisecond)

	done := make(chan struct{})
	go func() {
		defer close(done)
		runTranscriptViewer(scr, src, tr, tv)
	}()
	defer src.EndOverlay() // 失败路径上别把 overlay 留给后面的测试
	out := func() string { // 原始输出:帧的分隔符是 CSI 序列,不能先剥
		scr.mu.Lock()
		defer scr.mu.Unlock()
		return buf.String()
	}
	count := func(s, sub string) int { return strings.Count(tui.Strip(s), sub) }
	const legend, diffTitle = "灌回 scrollback", "diff ±3 上下文"
	// fits:最后一帧恰好填满给定尺寸的屏幕。
	fits := func(s string, width, height int) bool { return framePhysicalRows(lastFrame(s), width) == height }

	waitUntil(t, "查看器没有打开", out, func(s string) bool { return count(s, legend) >= 1 })
	src.dispatch([]inputEvent{{Kind: evDown}})            // 选中 grep 块
	src.dispatch([]inputEvent{{Kind: evEcho, Text: " "}}) // 展开明细
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "/"}}) // 搜索 hit
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "h"}})
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "i"}})
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "t"}})
	src.dispatch([]inputEvent{{Kind: evLine}}) // 采用查询词
	s := settle(out)
	if frame := lastFrame(s); !strings.Contains(frame, "/ hit") || !strings.Contains(frame, "hit 3") {
		t.Fatalf("准备条件:搜索行与展开的明细应在屏幕上, got %q", frame)
	}

	// 缩到 60×20 再恢复,期间不按任何键。
	resizeTo(src, notify, 60, 20)
	s = waitUntil(t, "缩到 60×20 后查看器没有重画", out, func(s string) bool { return fits(s, 60, 20) })
	if frame := lastFrame(s); !strings.Contains(frame, "/ hit") || !strings.Contains(frame, "hit 3") {
		t.Fatalf("缩窗后搜索行与展开的明细应保留, got %q", frame)
	}
	if strings.Contains(lastFrame(s), "键会") {
		t.Fatalf("60 列下图例折行,警示行应让位, got %q", firstLines(lastFrame(s), 1))
	}
	resizeTo(src, notify, 80, 24)
	waitUntil(t, "恢复到 80×24 后查看器没有重画", out, func(s string) bool { return fits(s, 80, 24) })
	if frame := lastFrame(out()); !strings.Contains(frame, "/ hit") || !strings.Contains(frame, "hit 3") {
		t.Fatalf("恢复后搜索行与展开的明细应保留, got %q", frame)
	}

	// 嵌套的全屏 diff:↑ 回到 write_file 块再按 d。
	src.dispatch([]inputEvent{{Kind: evUp}})
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "d"}})
	keyword := th.HighlightSyntax("var", "go")
	checkDiff := func(s string, expanded bool) {
		t.Helper()
		// #97:从原始帧验证词法色,并确认改窗和 z 切换后仍按文件语言着色。
		raw := s[strings.LastIndex(s, "\x1b[H\x1b[2J"):]
		frame := lastFrame(s)
		if !strings.Contains(raw, keyword) || !strings.Contains(frame, "+var value = 2") {
			t.Fatalf("全屏 diff 应给 Go 关键字着色, got %q", raw)
		}
		if strings.Contains(frame, "// end of file") != expanded {
			t.Fatalf("全文末行可见性应跟随 z, got %q", frame)
		}
	}
	s = waitUntil(t, "d 应打开全屏 diff", out, func(s string) bool {
		return fits(s, 80, 24) && strings.Contains(lastFrame(s), diffTitle)
	})
	checkDiff(s, false)
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "z"}})
	s = waitUntil(t, "z 应展开全文", out, func(s string) bool {
		return fits(s, 80, 24) && strings.Contains(lastFrame(s), "diff 全文")
	})
	checkDiff(s, true)
	resizeTo(src, notify, 44, 18)
	s = waitUntil(t, "diff 开着时缩窗没有重画", out, func(s string) bool {
		return fits(s, 44, 18) && strings.Contains(lastFrame(s), "diff 全文")
	})
	checkDiff(s, true)
	if !strings.Contains(lastFrame(s), "q/Esc/⏎ 退出") {
		t.Fatalf("diff 缩窗后键位行应仍在屏幕内, got %q", lastFrame(s))
	}
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "z"}})
	s = waitUntil(t, "窄屏下 z 应恢复折叠", out, func(s string) bool {
		return fits(s, 44, 18) && strings.Contains(lastFrame(s), diffTitle)
	})
	checkDiff(s, false)
	resizeTo(src, notify, 80, 24)
	waitUntil(t, "diff 开着时恢复尺寸没有重画", out, func(s string) bool {
		return fits(s, 80, 24) && strings.Contains(lastFrame(s), diffTitle)
	})

	// 退出 diff:这次改窗通知是 diff 消费的,查看器出帧前仍要对齐尺寸。
	resizeTo(src, notify, 60, 20)
	waitUntil(t, "diff 开着时缩窗(第二次)没有重画", out, func(s string) bool {
		return fits(s, 60, 20) && strings.Contains(lastFrame(s), diffTitle)
	})
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "q"}})
	s = waitUntil(t, "退出 diff 后查看器应按当前尺寸重画", out, func(s string) bool {
		return fits(s, 60, 20) && strings.Contains(lastFrame(s), "/ hit")
	})
	if !strings.Contains(lastFrame(s), "hit 3") {
		t.Fatalf("退出 diff 后展开的明细应保留, got %q", lastFrame(s))
	}
	if src.TakeResize() {
		t.Fatal("改窗通知已被查看器消费,通道里不该再挂着一枚")
	}

	// 退出键照常可用。
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "q"}})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("改窗之后查看器应仍响应退出键")
	}
}

// settle 等按键触发的重画都落定:连续两次读到的输出相同。
func settle(out func() string) string {
	s := out()
	for i := 0; i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
		cur := out()
		if cur == s {
			return s
		}
		s = cur // 上一帧还没落定,继续等
	}
	return s
}

// resumeViewer 的判据:固定布局的几何落后于终端才算改过窗。查看器消费了
// 通知之后主循环不会再触发 resize,全靠它把 REPL 拉回当前尺寸。
func TestReplScreenStaleSize(t *testing.T) {
	src, _ := newResizeAwareSrc(t, 80, 24)
	rs := newReplScreen(newScreenProfile(&bytes.Buffer{}, colorprofile.TrueColor), src)
	rs.alt = &altLayout{width: 80, height: 24}
	if rs.staleSize() {
		t.Fatal("尺寸没变不该算落后")
	}
	src.fixedW.Store(60)
	src.fixedH.Store(20)
	if !rs.staleSize() {
		t.Fatal("终端缩到 60×20 之后布局 80×24 应算落后")
	}
	src.fixedW.Store(80)
	src.fixedH.Store(24)
	if rs.staleSize() {
		t.Fatal("缩回去再恢复:尺寸与布局一致,不必重排")
	}
	src.fixedW.Store(0)
	src.fixedH.Store(0)
	if rs.staleSize() {
		t.Fatal("尺寸探测失败时不该误判(留给常规路径)")
	}
	src.fixedW.Store(60)
	src.fixedH.Store(20)
	rs.alt = nil
	if rs.staleSize() {
		t.Fatal("不在固定布局时不算落后")
	}
}

// 权限模态那条路径打开的 diff 不接改窗通知:通知照旧留给 REPL 主循环。
func TestDiffViewerFromModalLeavesResizeForRepl(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf bytes.Buffer
	scr := newScreenProfile(&buf, colorprofile.TrueColor)
	src, notify := newResizeAwareSrc(t, 80, 24)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runDiffViewer(scr, src, "old\n", "new\n", "a.txt")
	}()
	defer src.EndOverlay()
	out := func() string {
		scr.mu.Lock()
		defer scr.mu.Unlock()
		return tui.Strip(buf.String())
	}
	waitUntil(t, "diff 查看器没有打开", out, func(s string) bool { return strings.Contains(s, "diff ±3 上下文") })
	resizeTo(src, notify, 60, 20)
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "q"}})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("diff 查看器应退出")
	}
	if !src.TakeResize() {
		t.Fatal("模态路径没有消费改窗通知,它应仍挂在通道里")
	}
}

// Size 测试缝:钉住的值优先,还原后回到探测(测试里探测失败)。
func TestLineSourceFixedSizeSeam(t *testing.T) {
	src := newDispatchSrc()
	if w, h, err := src.Size(); err == nil || w != 0 || h != 0 {
		t.Fatalf("未钉住且无终端时探测应失败, got %d×%d err=%v", w, h, err)
	}
	if src.Width() != 80 || src.Height() != 24 {
		t.Fatalf("探测失败应给 80×24 兜底, got %d×%d", src.Width(), src.Height())
	}
	restore := src.SetFixedSize(60, 20)
	if w, h, err := src.Size(); err != nil || w != 60 || h != 20 || src.Width() != 60 || src.Height() != 20 {
		t.Fatalf("钉住后应按 60×20 报告, got %d×%d err=%v", w, h, err)
	}
	restore()
	if _, _, err := src.Size(); err == nil {
		t.Fatal("还原后应回到探测")
	}
	if src.ResizeEvents() != nil {
		t.Fatal("没有 resizer 时通知通道应为 nil")
	}
}
