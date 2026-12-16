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
	if !strings.Contains(streamView, "正在流式输出正文\n\n"+strings.Repeat("─", 80)) {
		t.Fatalf("expected 1 blank breathing line between live stream and top hairline:\n%s", streamView)
	}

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

// 回归 P0-3：已增量提交第一段后，若 EventTextFinalized 对首段做了空白修剪或轻微改写，
// 必须只提交剩余未提交段落，绝不重复打印已落盘的第一段。
func TestEventTextFinalizedRevisedOrTrimmedPrefixNeverDuplicates(t *testing.T) {
	cases := []struct {
		name         string
		deltas       []string
		finalText    string
		wantContains string
		wantAbsent   string
	}{
		{
			name:         "trimmed whitespace on paragraph 1",
			deltas:       []string{"  Para 1.  \n\n", "Para 2"},
			finalText:    "Para 1.\n\nPara 2",
			wantContains: "Para 2",
			wantAbsent:   "Para 1",
		},
		{
			name:         "revised wording in paragraph 1",
			deltas:       []string{"Para 1 original.\n\n", "Para 2 tail"},
			finalText:    "Para 1 revised.\n\nPara 2 tail",
			wantContains: "Para 2 tail",
			wantAbsent:   "Para 1",
		},
		{
			name:         "trailing blank lines trimmed on single committed paragraph",
			deltas:       []string{"Para 1.\n\n"},
			finalText:    "Para 1.",
			wantContains: "",
			wantAbsent:   "Para 1",
		},
		{
			name:         "re-split committed multi-line block does not duplicate Beta",
			deltas:       []string{"Alpha\nBeta\n\n"},
			finalText:    "Alpha\n\nBeta\n\nTail",
			wantContains: "Tail",
			wantAbsent:   "Beta",
		},
		{
			name:         "revised intro without blank separator preserves new body line",
			deltas:       []string{"Intro\n\n"},
			finalText:    "Intro revised\nImportant result",
			wantContains: "Important result",
			wantAbsent:   "Intro revised",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestModel(nil)
			m.running = true
			m.turnID = 50

			var incremental string
			for _, d := range tc.deltas {
				incremental += extractPrintText(m.handleStreamItem(streamItem{
					turnID: 50,
					event:  &runner.Event{Kind: runner.EventTextDelta, BlockID: "b1", Text: d},
				}))
			}
			if strings.TrimSpace(incremental) == "" {
				t.Fatalf("expected initial block committed incrementally, got %q", incremental)
			}

			finalOut := extractPrintText(m.handleStreamItem(streamItem{
				turnID: 50,
				event:  &runner.Event{Kind: runner.EventTextFinalized, BlockID: "b1", Text: tc.finalText},
			}))
			if tc.wantAbsent != "" && strings.Contains(finalOut, tc.wantAbsent) {
				t.Fatalf("EventTextFinalized duplicated %q in %q", tc.wantAbsent, finalOut)
			}
			if tc.wantContains == "" && strings.TrimSpace(finalOut) != "" {
				t.Fatalf("expected empty finalized output, got %q", finalOut)
			}
			if tc.wantContains != "" && !strings.Contains(finalOut, tc.wantContains) {
				t.Fatalf("expected finalized output containing %q, got %q", tc.wantContains, finalOut)
			}
		})
	}
}

// 回归 P1-1：同批次内既有待提交正文又有权限问询时，必须先顺序执行 Println 将正文写入 scrollback，
// 再通过后续消息激活审批条，绝不在 Println 之前抢先弹出审批。
func TestBatchedApprovalWaitsUntilPrecedingPrintBlocksCommit(t *testing.T) {
	m := newTestModel(nil)
	m.running = true
	m.turnID = 51

	replyCh := make(chan permission.AskResponse, 1)
	batch := streamBatchMsg{
		{turnID: 51, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "p1", Text: "Before approval.\n\n"}},
		{turnID: 51, prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "sess-1",
				CallID:    "call-order",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo ok"},
			},
			reply: replyCh,
		}},
	}

	_, cmd := m.Update(batch)
	if m.focus == focusApproval || m.approval != nil {
		t.Fatalf("approval activated prematurely before preceding Println executed: focus=%v approval=%+v", m.focus, m.approval)
	}
	if cmd == nil {
		t.Fatal("expected ordered Sequence cmd")
	}

	seqMsg := cmd()
	rv := reflect.ValueOf(seqMsg)
	if rv.Kind() != reflect.Slice || rv.Len() != 2 {
		t.Fatalf("expected 2-step Sequence [Println, deferred batch], got %T (len=%d)", seqMsg, rv.Len())
	}

	// 第 1 步是 tea.Println：执行后输出正文，此时审批条仍未激活。
	step0 := rv.Index(0).Interface().(tea.Cmd)
	printed := ansi.Strip(fmt.Sprint(step0()))
	if !strings.Contains(printed, "Before approval.") {
		t.Fatalf("step 0 expected Println of preceding prose, got %q", printed)
	}
	if m.focus == focusApproval || m.approval != nil {
		t.Fatal("approval must remain inactive until step 1 deferred batch is processed")
	}

	// 第 2 步派发剩余批次：此时才激活审批条。
	step1 := rv.Index(1).Interface().(tea.Cmd)
	deferredMsg := step1()
	_, _ = m.Update(deferredMsg)
	if m.focus != focusApproval || m.approval == nil || m.approval.Req.CallID != "call-order" {
		t.Fatalf("deferred batch did not activate approval bar: focus=%v approval=%+v", m.focus, m.approval)
	}

	// 同批次内待提交正文 + done 同样先执行 Println，再经后续消息进入 finishTurn。
	m2 := newTestModel(nil)
	m2.running = true
	m2.turnID = 52
	_, doneCmd := m2.Update(streamBatchMsg{
		{turnID: 52, event: &runner.Event{Kind: runner.EventTextDelta, BlockID: "p2", Text: "Before done.\n\n"}},
		{turnID: 52, done: &runner.TurnResult{Outcome: runner.TurnOK}},
	})
	if !m2.running || m2.turnEnded {
		t.Fatalf("finishTurn ran prematurely before Println: running=%v ended=%v", m2.running, m2.turnEnded)
	}
	rvDone := reflect.ValueOf(doneCmd())
	if rvDone.Kind() != reflect.Slice || rvDone.Len() != 2 {
		t.Fatalf("expected 2-step Sequence for batched done, got %v (len=%d)", rvDone.Kind(), rvDone.Len())
	}
	if p := ansi.Strip(fmt.Sprint(rvDone.Index(0).Interface().(tea.Cmd)())); !strings.Contains(p, "Before done.") {
		t.Fatalf("step 0 expected Println before done, got %q", p)
	}
	if !m2.running || m2.turnEnded {
		t.Fatal("finishTurn must wait for step 1 deferred done batch")
	}
	_, _ = m2.Update(rvDone.Index(1).Interface().(tea.Cmd)())
	if m2.running || !m2.turnEnded {
		t.Fatalf("deferred done batch did not finish turn: running=%v ended=%v", m2.running, m2.turnEnded)
	}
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
