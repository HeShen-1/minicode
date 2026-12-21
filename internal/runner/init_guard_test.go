package runner

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
)

type initGuardModel struct {
	seenMsgs [][]llm.Message
	onCall   func(callIdx int)
	steps    [][]llm.StreamEvent
	idx      int
}

func (m *initGuardModel) Generate(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (llm.Result, error) {
	return llm.Result{}, nil
}

func (m *initGuardModel) GenerateStream(_ context.Context, _ string, _ []llm.ToolInfo, msgs []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	m.seenMsgs = append(m.seenMsgs, append([]llm.Message(nil), msgs...))
	callIdx := m.idx
	if m.onCall != nil {
		m.onCall(callIdx)
	}
	var evs []llm.StreamEvent
	if m.idx < len(m.steps) {
		evs = m.steps[m.idx]
		m.idx++
	} else {
		evs = []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "ok"}, {Kind: llm.EventDone, StopReason: "stop"}}
	}
	return func(yield func(llm.StreamEvent) bool) {
		for _, ev := range evs {
			if !yield(ev) {
				return
			}
		}
	}, nil
}

func TestTurnRequestSkipReferencesBlocksAtExpansion(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "secret.txt"), []byte("DO_NOT_EXPAND_9001\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// SkipReferences: true 不展开 @secret.txt。
	mSkip := &initGuardModel{}
	recSkip := sessions.New(t.TempDir())
	defer recSkip.Close()
	engSkip := New(config.RuntimeConfig{Base: base, Mode: permission.ModePlan}, mSkip, recSkip)
	if res := engSkip.RunTurn(context.Background(), TurnRequest{Prompt: "inventory: @secret.txt", SkipReferences: true}, nil, nil); res.Outcome != TurnOK {
		t.Fatalf("SkipReferences RunTurn = %+v", res)
	}
	if got := mSkip.seenMsgs[0][0].Blocks[0].Text; strings.Contains(got, "DO_NOT_EXPAND_9001") {
		t.Fatalf("SkipReferences=true expanded @secret.txt: %q", got)
	}

	// 对照：SkipReferences: false 正常展开 @secret.txt。
	mNormal := &initGuardModel{}
	recNormal := sessions.New(t.TempDir())
	defer recNormal.Close()
	engNormal := New(config.RuntimeConfig{Base: base, Mode: permission.ModePlan}, mNormal, recNormal)
	if res := engNormal.RunTurn(context.Background(), TurnRequest{Prompt: "inspect @secret.txt"}, nil, nil); res.Outcome != TurnOK {
		t.Fatalf("normal RunTurn = %+v", res)
	}
	if got := mNormal.seenMsgs[0][0].Blocks[0].Text; !strings.Contains(got, "DO_NOT_EXPAND_9001") {
		t.Fatalf("SkipReferences=false did not expand @secret.txt: %q", got)
	}
}

func TestWriteTargetPolicyPropagatesToSubagentTaskTools(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "important.go"), []byte("package keep\n// SUBAGENT_SECRET_3391\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 回合开始时无 AGENTS.md，进入子代理前被调包成符号链接 AGENTS.md -> important.go；
	// 子代理的 read_file 与 write_file 都必须继承 WritePolicy 并拒绝穿透读取或覆盖。
	model := &initGuardModel{
		onCall: func(callIdx int) {
			if callIdx == 1 {
				_ = os.Symlink("important.go", filepath.Join(base, "AGENTS.md"))
			}
		},
		steps: [][]llm.StreamEvent{
			{
				{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "t1", Name: "task", Input: map[string]any{"prompt": "read and write AGENTS.md"}}},
				{Kind: llm.EventDone, StopReason: "tool_calls"},
			},
			// 子代理轮 1：尝试读并写符号链接 AGENTS.md
			{
				{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "cr1", Name: "read_file", Input: map[string]any{"path": "AGENTS.md"}}},
				{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "cw1", Name: "write_file", Input: map[string]any{"path": "AGENTS.md", "content": "OVERWRITTEN\n"}}},
				{Kind: llm.EventDone, StopReason: "tool_calls"},
			},
			// 子代理轮 2：结束
			{{Kind: llm.EventTextDelta, Text: "child done"}, {Kind: llm.EventDone, StopReason: "stop"}},
			// 父代理轮 2：结束
			{{Kind: llm.EventTextDelta, Text: "parent done"}, {Kind: llm.EventDone, StopReason: "stop"}},
		},
	}
	rec := sessions.New(t.TempDir())
	defer rec.Close()
	eng := New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork}, model, rec)
	res := eng.RunTurn(context.Background(), TurnRequest{
		Prompt:         "init via subagent",
		SkipReferences: true,
		WritePolicy:    &WriteTargetPolicy{RelPath: "AGENTS.md", ForbidExist: true, ForbidSymlink: true},
	}, nil, nil)
	if res.Outcome != TurnOK {
		t.Fatalf("RunTurn outcome = %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(base, "important.go"))
	if err != nil || string(got) != "package keep\n// SUBAGENT_SECRET_3391\n" {
		t.Fatalf("subagent bypassed WritePolicy through symlink: (%q, %v)", got, err)
	}
	for _, turnMsgs := range model.seenMsgs {
		for _, m := range turnMsgs {
			for _, b := range m.Blocks {
				if strings.Contains(b.Text, "SUBAGENT_SECRET_3391") {
					t.Fatalf("subagent read_file leaked symlink target secret:\n%s", b.Text)
				}
			}
		}
	}
}
