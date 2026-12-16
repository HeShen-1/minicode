package ui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
)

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
