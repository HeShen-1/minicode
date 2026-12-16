package ui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

func TestIncrementalParagraphCommitAndNoDuplication(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 30

	// 1) 首段尚未出现 \n\n：停留在底部实时预览，不提前提交到 scrollback。
	cmd1 := m.handleStreamItem(streamItem{
		turnID: 30,
		event:  &runner.Event{Kind: runner.EventTextDelta, BlockID: "blk1", Text: "First paragraph."},
	})
	if out := extractPrintText(cmd1); out != "" {
		t.Fatalf("paragraph 1 without \\n\\n should not commit yet, got %q", out)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "First paragraph.") {
		t.Fatalf("expected paragraph 1 in live View:\n%s", ansi.Strip(m.View().Content))
	}

	// 2) 收到 \n\n 与第二段前缀：第一段立刻提交到 scrollback，View 仅保留第二段。
	cmd2 := m.handleStreamItem(streamItem{
		turnID: 30,
		event:  &runner.Event{Kind: runner.EventTextDelta, BlockID: "blk1", Text: "\n\nSecond still typing"},
	})
	out2 := extractPrintText(cmd2)
	if !strings.Contains(out2, "First paragraph.") {
		t.Fatalf("expected paragraph 1 committed immediately on \\n\\n, got %q", out2)
	}
	if strings.Contains(out2, "Second still typing") {
		t.Fatalf("unterminated paragraph 2 committed prematurely: %q", out2)
	}
	viewPlain := ansi.Strip(m.View().Content)
	if strings.Contains(viewPlain, "First paragraph.") {
		t.Fatalf("already-committed paragraph 1 still lingering in View:\n%s", viewPlain)
	}
	if !strings.Contains(viewPlain, "Second still typing") {
		t.Fatalf("expected paragraph 2 in live View:\n%s", viewPlain)
	}

	// 3) EventTextFinalized 到达：只提交未落盘的第二段，绝不重复提交第一段。
	cmdFinal := m.handleStreamItem(streamItem{
		turnID: 30,
		event:  &runner.Event{Kind: runner.EventTextFinalized, BlockID: "blk1", Text: "First paragraph.\n\nSecond still typing"},
	})
	outFinal := extractPrintText(cmdFinal)
	if strings.Contains(outFinal, "First paragraph.") {
		t.Fatalf("EventTextFinalized duplicated already-committed paragraph 1: %q", outFinal)
	}
	if !strings.Contains(outFinal, "\nSecond still typing") {
		t.Fatalf("EventTextFinalized missing remaining paragraph 2 with blank separator: %q", outFinal)
	}
	if len(m.streamBlocks) != 0 || len(m.streamOrder) != 0 {
		t.Fatalf("expected streamBlocks cleared after finalize, got %+v", m.streamBlocks)
	}
}

func TestIncrementalCommitDoesNotSplitUnclosedCodeFenceOrMidTable(t *testing.T) {
	// 1) 未闭合 ``` 与 ~~~ 围栏内的 \n\n 不得提前切分；围栏闭合且出现顶层空行后整块原子提交。
	for _, tc := range []struct {
		name   string
		open   string
		close  string
		marker string
	}{
		{"backtick fence", "```go\nfunc a() {}\n\nfunc b() {}\n", "```\n\nAfter backtick", "func b() {}"},
		{"tilde fence", "~~~sh\necho one\n\necho two\n", "~~~\n\nAfter tilde", "echo two"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(nil)
			m.running = true
			m.turnID = 31

			cmdOpen := m.handleStreamItem(streamItem{
				turnID: 31,
				event:  &runner.Event{Kind: runner.EventTextDelta, BlockID: "code", Text: tc.open},
			})
			if out := extractPrintText(cmdOpen); out != "" {
				t.Fatalf("unclosed fence split prematurely on internal \\n\\n: %q", out)
			}

			cmdClose := m.handleStreamItem(streamItem{
				turnID: 31,
				event:  &runner.Event{Kind: runner.EventTextDelta, BlockID: "code", Text: tc.close},
			})
			outClose := extractPrintText(cmdClose)
			if !strings.Contains(outClose, tc.marker) {
				t.Fatalf("closed fence block did not commit atomically: %q", outClose)
			}
			if !strings.Contains(ansi.Strip(m.View().Content), "After ") {
				t.Fatalf("trailing text after closed fence missing from View:\n%s", ansi.Strip(m.View().Content))
			}

			cmdFinal := m.handleStreamItem(streamItem{
				turnID: 31,
				event:  &runner.Event{Kind: runner.EventTextFinalized, BlockID: "code", Text: tc.open + tc.close},
			})
			outFinal := extractPrintText(cmdFinal)
			if strings.Contains(outFinal, tc.marker) {
				t.Fatalf("EventTextFinalized duplicated already-committed fenced code: %q", outFinal)
			}
			if !strings.Contains(outFinal, "After ") {
				t.Fatalf("EventTextFinalized missing trailing paragraph: %q", outFinal)
			}
		})
	}

	// 2) 表格行间只有单 \n，流式过程不拆表；表尾 \n\n 到达后整张对齐表原子提交。
	m := newTestModel(nil)
	m.running = true
	m.turnID = 32
	part1 := "| ColA | ColB |\n| --- | --- |\n| r1a | r1b |\n"
	part2 := "| r2a | r2b |\n\nAfter table"
	if out := extractPrintText(m.handleStreamItem(streamItem{
		turnID: 32,
		event:  &runner.Event{Kind: runner.EventTextDelta, BlockID: "tbl", Text: part1},
	})); out != "" {
		t.Fatalf("mid-table split prematurely: %q", out)
	}
	out2 := extractPrintText(m.handleStreamItem(streamItem{
		turnID: 32,
		event:  &runner.Event{Kind: runner.EventTextDelta, BlockID: "tbl", Text: part2},
	}))
	if !strings.Contains(out2, "─┼─") || !strings.Contains(out2, "r1a") || !strings.Contains(out2, "r2b") {
		t.Fatalf("completed table did not commit cleanly:\n%s", out2)
	}
	if strings.Contains(out2, "After table") {
		t.Fatalf("text after table committed prematurely:\n%s", out2)
	}
}

func TestWaitStreamCmdBatchedCoalescingPreservesOrderAndBoundaries(t *testing.T) {
	ch := make(chan streamItem, 16)
	progDone := make(chan struct{})
	defer close(progDone)

	// 连续 4 条 A 文本增量 + 1 条 B 文本增量（不同 BlockID 边界）+ FinalA + 审批问询 + Done。
	for _, tok := range []string{"hel", "lo ", "wor", "ld"} {
		ch <- streamItem{turnID: 5, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "A", Text: tok}}
	}
	ch <- streamItem{turnID: 5, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "B", Text: "other"}}
	ch <- streamItem{turnID: 5, event: &runner.Event{Kind: runner.EventTextFinalized, BlockID: "A", Text: "hello world"}}
	promptEnv := &promptEnvelope{req: permission.PromptRequest{CallID: "c1"}}
	ch <- streamItem{turnID: 5, prompt: promptEnv}
	ch <- streamItem{turnID: 5, done: &runner.TurnResult{Outcome: runner.TurnOK}}

	msg1 := waitStreamCmd(5, ch, progDone)()
	batch, ok := msg1.(streamBatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("first waitStreamCmd = %T (%+v), want streamBatchMsg of len 2", msg1, msg1)
	}
	if batch[0].event == nil || batch[0].event.BlockID != "A" || batch[0].event.Text != "hello world" {
		t.Fatalf("batch[0] = %+v, want coalesced A='hello world'", batch[0])
	}
	if batch[1].event == nil || batch[1].event.BlockID != "B" || batch[1].event.Text != "other" {
		t.Fatalf("batch[1] = %+v, want boundary B='other'", batch[1])
	}

	// 后续非增量事件按原 FIFO 顺序零丢失到达。
	msg2 := waitStreamCmd(5, ch, progDone)().(streamItem)
	if msg2.event == nil || msg2.event.Kind != runner.EventTextFinalized {
		t.Fatalf("msg2 = %+v, want EventTextFinalized", msg2)
	}
	msg3 := waitStreamCmd(5, ch, progDone)().(streamItem)
	if msg3.prompt != promptEnv {
		t.Fatalf("msg3 = %+v, want promptEnvelope", msg3)
	}
	msg4 := waitStreamCmd(5, ch, progDone)().(streamItem)
	if msg4.done == nil || msg4.done.Outcome != runner.TurnOK {
		t.Fatalf("msg4 = %+v, want TurnOK done", msg4)
	}

	// 思考增量同样合批，并在 EventThinkingFinalized 处立即停止而不丢失。
	ch <- streamItem{turnID: 5, event: &runner.Event{Kind: runner.EventThinkingDelta, BlockID: "T", Text: "part1 "}}
	ch <- streamItem{turnID: 5, event: &runner.Event{Kind: runner.EventThinkingDelta, BlockID: "T", Text: "part2"}}
	ch <- streamItem{turnID: 5, event: &runner.Event{Kind: runner.EventThinkingFinalized, BlockID: "T", Text: "part1 part2", DurationMS: 300}}
	msgT := waitStreamCmd(5, ch, progDone)().(streamBatchMsg)
	if len(msgT) != 2 || msgT[0].event.Text != "part1 part2" || msgT[1].event.Kind != runner.EventThinkingFinalized {
		t.Fatalf("thinking batch = %+v, want [merged thinking delta, finalized]", msgT)
	}
}

func TestLayoutBreathingRoomComposerFrameAndStatusTransitions(t *testing.T) {
	m := newTestModel(nil)

	// 1) Init() 在启动头后附加 1 个呼吸空行。
	initOut := extractPrintText(m.Init())
	if !strings.Contains(initOut, "minicode") || !strings.Contains(initOut, "\n") {
		t.Fatalf("Init() should print header with trailing blank line, got %q", initOut)
	}

	// 2) 标准高度（80x24）下输入框带上下双细线；极矮视口（40x5）优雅省去底线且不越界。
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	idlePlain := ansi.Strip(m.View().Content)
	if got := strings.Count(idlePlain, strings.Repeat("─", 80)); got != 2 {
		t.Fatalf("80x24 idle View expected top + bottom composer hairlines (2), got %d:\n%s", got, idlePlain)
	}

	m.width, m.height = 40, 5
	shortPlain := ansi.Strip(m.View().Content)
	if lines := strings.Split(shortPlain, "\n"); len(lines) > 5 {
		t.Fatalf("40x5 View exceeded height 5 (%d):\n%s", len(lines), shortPlain)
	}
	if got := strings.Count(shortPlain, strings.Repeat("─", 40)); got != 1 {
		t.Fatalf("40x5 tight viewport should drop bottom hairline first (want 1 divider), got %d:\n%s", got, shortPlain)
	}

	// 3) 状态栏清晰迁移：thinking -> streaming（输出中/streaming）-> running -> ready；
	// 且流式内容与顶部细线之间保留 1 行呼吸空行。
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.setLang(i18n.LangZH)
	m.running = true
	m.turnID = 40

	m.handleStreamItem(streamItem{turnID: 40, event: &runner.Event{Kind: runner.EventThinkingDelta, BlockID: "1", Text: "正在思考"}})
	if !strings.Contains(ansi.Strip(m.View().Content), "思考中") {
		t.Fatalf("expected 思考中 status during thinking:\n%s", ansi.Strip(m.View().Content))
	}

	m.handleStreamItem(streamItem{turnID: 40, event: &runner.Event{Kind: runner.EventThinkingFinalized, BlockID: "1", Text: "正在思考", DurationMS: 500}})
	cmdStream := m.handleStreamItem(streamItem{turnID: 40, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "1", Text: "正在流式输出正文"}})
	_ = cmdStream
	streamView := ansi.Strip(m.View().Content)
	if !strings.Contains(streamView, "输出中") {
		t.Fatalf("expected 输出中 status once text deltas arrive:\n%s", streamView)
	}
	streamLines := strings.Split(streamView, "\n")
	if len(streamLines) < 2 || !strings.Contains(streamLines[0], "正在流式输出正文") || streamLines[1] != "" {
		t.Fatalf("expected live stream at top of View followed by blank gap:\n%s", streamView)
	}
	// 满屏后 filler 归零，流式正文与顶部分隔线之间仍保持恰好 1 行呼吸空行。
	savedCommitted := m.committedLines
	m.committedLines = 40
	fullStreamView := ansi.Strip(m.View().Content)
	if !strings.Contains(fullStreamView, "正在流式输出正文\n\n"+strings.Repeat("─", 80)) {
		t.Fatalf("expected exact 1 blank breathing line between live stream and top hairline once full:\n%s", fullStreamView)
	}
	m.committedLines = savedCommitted

	// 思考定稿后紧跟的正文自动插入 1 行留白。
	finalProse := extractPrintText(m.handleStreamItem(streamItem{
		turnID: 40,
		event:  &runner.Event{Kind: runner.EventTextFinalized, BlockID: "1", Text: "正在流式输出正文"},
	}))
	if !strings.Contains(finalProse, "\n正在流式输出正文") {
		t.Fatalf("expected blank separator between committed thinking and prose, got %q", finalProse)
	}

	m.handleStreamItem(streamItem{turnID: 40, event: &runner.Event{
		Kind: runner.EventToolStart,
		Tool: &runner.ToolEvent{CallID: "t1", Name: "read_file", Text: "a.go"},
	}})
	if !strings.Contains(ansi.Strip(m.View().Content), "执行中") {
		t.Fatalf("expected 执行中 status during tool run:\n%s", ansi.Strip(m.View().Content))
	}

	m.finishTurn(&runner.TurnResult{Outcome: runner.TurnOK})
	if !strings.Contains(ansi.Strip(m.View().Content), "就绪") {
		t.Fatalf("expected 就绪 status after turn completes:\n%s", ansi.Strip(m.View().Content))
	}
}

func TestBottomDockedPrimaryScreenLayout(t *testing.T) {
	t.Run("startup 120x40 docks composer at bottom with exact cursor row", func(t *testing.T) {
		m := newTestModel(nil)
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		initOut := extractPrintText(m.Init())
		if !strings.Contains(initOut, "minicode") {
			t.Fatalf("expected header printed on Init, got %q", initOut)
		}
		if m.committedLines != 2 {
			t.Fatalf("committedLines after Init = %d, want 2", m.committedLines)
		}
		v := m.View()
		if v.AltScreen || v.MouseMode != tea.MouseModeNone {
			t.Fatalf("must stay in primary-screen inline mode: AltScreen=%v MouseMode=%v", v.AltScreen, v.MouseMode)
		}
		lines := strings.Split(ansi.Strip(v.Content), "\n")
		if len(lines) > 40 {
			t.Fatalf("View height %d > 40", len(lines))
		}
		// 2 committed + 37 view = 39 (height - 1 safety margin)，底部状态栏停靠在末行。
		if len(lines) != 37 {
			t.Fatalf("120x40 startup View lines = %d, want 37 (39 - 2 committed)", len(lines))
		}
		if v.Cursor == nil {
			t.Fatal("expected non-nil input cursor on idle startup")
		}
		if v.Cursor.Y < 0 || v.Cursor.Y >= len(lines) || !strings.HasPrefix(lines[v.Cursor.Y], "› ") {
			t.Fatalf("cursor.Y=%d did not land on input row %q (total %d lines)", v.Cursor.Y, lines[max(0, min(v.Cursor.Y, len(lines)-1))], len(lines))
		}
		if !strings.Contains(lines[len(lines)-1], "ready") {
			t.Fatalf("bottom bar should sit on final View row, got %q", lines[len(lines)-1])
		}
	})

	t.Run("mid-turn streaming 120x40 stays compact above composer and re-docks on finish", func(t *testing.T) {
		m := newTestModel(nil)
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		_ = extractPrintText(m.Init())
		m.running = true
		m.turnID = 60
		_ = extractPrintText(m.commitPrintln(RenderUserPrompt("hello", m.width, m.pal)))

		m.handleStreamItem(streamItem{turnID: 60, event: &runner.Event{Kind: runner.EventThinkingDelta, BlockID: "t1", Text: "analyzing architecture"}})
		m.handleStreamItem(streamItem{turnID: 60, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "p1", Text: "Streaming answer line"}})

		v := m.View()
		lines := strings.Split(ansi.Strip(v.Content), "\n")
		thinkIdx, streamIdx, dividerIdx := -1, -1, -1
		divider := strings.Repeat("─", 120)
		for i, l := range lines {
			if thinkIdx < 0 && strings.Contains(l, "analyzing architecture") {
				thinkIdx = i
			}
			if streamIdx < 0 && strings.Contains(l, "Streaming answer line") {
				streamIdx = i
			}
			if dividerIdx < 0 && l == divider {
				dividerIdx = i
			}
		}
		if thinkIdx < 0 || streamIdx < 0 || dividerIdx < 0 {
			t.Fatalf("missing sections: think=%d stream=%d divider=%d\n%s", thinkIdx, streamIdx, dividerIdx, strings.Join(lines, "\n"))
		}
		// 运行期暂停底部填充（filler==0），避免 140x36->140x8 缩窗把流式正文与空白行重复推入 scrollback；
		// 流式尾部与顶部分隔线之间保持恰好 1 行呼吸空行。
		if !(thinkIdx < streamIdx && dividerIdx == streamIdx+2) {
			t.Fatalf("expected compact live stream with 1 breathing line before divider: think=%d stream=%d divider=%d", thinkIdx, streamIdx, dividerIdx)
		}
		if v.Cursor == nil || !strings.HasPrefix(lines[v.Cursor.Y], "› ") {
			t.Fatalf("mid-turn cursor %+v did not align with input row", v.Cursor)
		}

		// 回合结束后恢复底部停靠布局。
		_ = extractPrintText(m.finishTurn(&runner.TurnResult{Outcome: runner.TurnOK}))
		vIdle := m.View()
		idleLines := strings.Split(ansi.Strip(vIdle.Content), "\n")
		if len(idleLines) != 39-m.committedLines {
			t.Fatalf("post-turn idle View lines = %d, want %d (committed=%d)", len(idleLines), 39-m.committedLines, m.committedLines)
		}
		if vIdle.Cursor == nil || !strings.HasPrefix(idleLines[vIdle.Cursor.Y], "› ") {
			t.Fatalf("post-turn idle cursor %+v did not align with docked input row", vIdle.Cursor)
		}
	})

	t.Run("full-screen growth drops filler to zero", func(t *testing.T) {
		m := newTestModel(nil)
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		_ = extractPrintText(m.Init())
		for i := 0; i < 40; i++ {
			_ = extractPrintText(m.commitPrintln(fmt.Sprintf("history line %02d", i)))
		}
		if m.committedLines < 40 {
			t.Fatalf("committedLines = %d, want >= 40", m.committedLines)
		}
		v := m.View()
		lines := strings.Split(ansi.Strip(v.Content), "\n")
		// 仅保留顶部细线 + 输入框 + 底部细线 + 状态栏（4 行），零冗余空白。
		if len(lines) != 4 {
			t.Fatalf("full-screen idle View lines = %d, want 4 (zero filler):\n%s", len(lines), strings.Join(lines, "\n"))
		}
		if v.Cursor == nil || v.Cursor.Y != 1 || !strings.HasPrefix(lines[v.Cursor.Y], "› ") {
			t.Fatalf("full-screen cursor %+v expected row 1, lines=%q", v.Cursor, lines)
		}
		// resize 缩窄后 committedLines 保持单调不倒退。
		before := m.committedLines
		m.Update(tea.WindowSizeMsg{Width: 40, Height: 16})
		if m.committedLines < before {
			t.Fatalf("committedLines shrank on resize: before=%d after=%d", before, m.committedLines)
		}
	})

	t.Run("short terminals 40x8 and 40x10 dock within height-1 budget", func(t *testing.T) {
		for _, sz := range [][2]int{{40, 8}, {40, 10}} {
			m := newTestModel(nil)
			m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			_ = extractPrintText(m.Init())
			v := m.View()
			lines := strings.Split(ansi.Strip(v.Content), "\n")
			wantViewLines := (sz[1] - 1) - m.committedLines
			if len(lines) != wantViewLines {
				t.Fatalf("size %v View height = %d, want %d (committed=%d):\n%s", sz, len(lines), wantViewLines, m.committedLines, strings.Join(lines, "\n"))
			}
			if v.Cursor == nil || !strings.HasPrefix(lines[v.Cursor.Y], "› ") {
				t.Fatalf("size %v cursor %+v not aligned with input row:\n%s", sz, v.Cursor, strings.Join(lines, "\n"))
			}
		}
	})

	t.Run("committedVisualRows counts newlines, ANSI, wrapping, and CJK accurately", func(t *testing.T) {
		pal := NewPalette(true)
		if got := committedVisualRows("", 80); got != 0 {
			t.Fatalf("empty = %d, want 0", got)
		}
		if got := committedVisualRows("hello", 80); got != 1 {
			t.Fatalf("single = %d, want 1", got)
		}
		if got := committedVisualRows("header\n", 80); got != 2 {
			t.Fatalf("trailing newline = %d, want 2", got)
		}
		if got := committedVisualRows(pal.Brand.Render("1234567890"), 10); got != 1 {
			t.Fatalf("exact ANSI width 10 = %d, want 1", got)
		}
		if got := committedVisualRows("12345678901", 10); got != 2 {
			t.Fatalf("11 cols at width 10 = %d, want 2", got)
		}
		// 6 个中文字符 = 12 显示列，在 10 列宽下折为 2 行。
		if got := committedVisualRows("一二三四五六", 10); got != 2 {
			t.Fatalf("6 CJK chars at width 10 = %d, want 2", got)
		}
		// 回归 P1：41 个中文字符（82 显示列）在 41 列终端下按 20+20+1 折为 3 行，而非 ceil(82/41)=2。
		if got := committedVisualRows(strings.Repeat("中", 41), 41); got != 3 {
			t.Fatalf("41 CJK chars at width 41 = %d, want 3", got)
		}
	})
}

// extractPrintText 仅展开 tea.Println / tea.Sequence / tea.Batch 的打印文本，不阻塞在 waitStreamCmd 上。
func extractPrintText(cmd tea.Cmd) string {
	if cmd == nil {
		return ""
	}
	var out strings.Builder
	var walk func(c tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if msg == nil {
			return
		}
		switch v := msg.(type) {
		case tea.BatchMsg:
			for _, sub := range v {
				walk(sub)
			}
		default:
			rv := reflect.ValueOf(msg)
			if rv.Kind() == reflect.Slice && rv.Type().Elem() == reflect.TypeOf((tea.Cmd)(nil)) {
				// Sequence 中通常前项为 tea.Println，末项为阻塞 waitStreamCmd；仅展开非末项或单项打印。
				limit := rv.Len()
				if limit > 1 {
					limit--
				}
				for i := 0; i < limit; i++ {
					walk(rv.Index(i).Interface().(tea.Cmd))
				}
				return
			}
			s := ansi.Strip(fmt.Sprint(msg))
			if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
				s = s[1 : len(s)-1]
			}
			out.WriteString(s)
		}
	}
	walk(cmd)
	return out.String()
}
