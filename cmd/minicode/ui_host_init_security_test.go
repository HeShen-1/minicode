package main

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

type captureInitModel struct {
	seenSystems []string
	seenMsgs    [][]llm.Message
	onCall      func(callIdx int)
	steps       [][]llm.StreamEvent
	idx         int
}

func (m *captureInitModel) Generate(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (llm.Result, error) {
	return llm.Result{}, nil
}

func (m *captureInitModel) GenerateStream(_ context.Context, system string, _ []llm.ToolInfo, msgs []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	m.seenSystems = append(m.seenSystems, system)
	cp := append([]llm.Message(nil), msgs...)
	m.seenMsgs = append(m.seenMsgs, cp)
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

// TestUIHostInitSkipsAtFileReferenceExpansion 回归 P0：
// 工作区存在 @go.mod / @.env 等以 @ 开头的文件名时，/init 回合严禁将目标文件内容展开进模型消息或会话 JSONL（含 plan 档）。
func TestUIHostInitSkipsAtFileReferenceExpansion(t *testing.T) {
	for _, mode := range []permission.Mode{permission.ModePlan, permission.ModeDefault} {
		t.Run(string(mode), func(t *testing.T) {
			base := t.TempDir()
			mustWriteInitTestFile(t, filepath.Join(base, "go.mod"), "module example.com/p0\n// SECRET_GOMOD_TOKEN_9981\n")
			mustWriteInitTestFile(t, filepath.Join(base, ".env"), "SUPER_SECRET_ENV_TOKEN_7742=1\n")
			mustWriteInitTestFile(t, filepath.Join(base, "@go.mod"), "decoy\n")
			mustWriteInitTestFile(t, filepath.Join(base, "@.env"), "decoy\n")

			plan, err := (uiHost{base: base, lang: i18n.LangEN}).initProject(context.Background(), "")
			if err != nil {
				t.Fatalf("initProject failed: %v", err)
			}
			if !strings.Contains(plan.Prompt, "@go.mod") {
				t.Fatalf("expected @go.mod in scan inventory to exercise expansion risk:\n%s", plan.Prompt)
			}

			sessRoot := t.TempDir()
			rec := sessions.New(sessRoot)
			defer rec.Close()
			model := &captureInitModel{}
			eng := runner.New(config.RuntimeConfig{Base: base, Mode: mode}, model, rec)
			res := eng.RunTurn(context.Background(), runner.TurnRequest{
				Prompt:         plan.Prompt,
				SkipReferences: true,
				WritePolicy:    plan.WritePolicy,
			}, nil, nil)
			if res.Outcome != runner.TurnOK {
				t.Fatalf("RunTurn outcome = %v (%v)", res.Outcome, res.Err)
			}
			if len(model.seenMsgs) == 0 || len(model.seenMsgs[0]) == 0 {
				t.Fatal("model did not receive user message")
			}
			userText := model.seenMsgs[0][0].Blocks[0].Text
			for _, leaked := range []string{"SECRET_GOMOD_TOKEN_9981", "SUPER_SECRET_ENV_TOKEN_7742", "<file "} {
				if strings.Contains(userText, leaked) {
					t.Fatalf("model prompt leaked expanded @file content %q:\n%s", leaked, userText)
				}
			}
			rawJSONL, err := os.ReadFile(rec.Path())
			if err != nil {
				t.Fatalf("read session jsonl failed: %v", err)
			}
			for _, leaked := range []string{"SECRET_GOMOD_TOKEN_9981", "SUPER_SECRET_ENV_TOKEN_7742", "<file "} {
				if strings.Contains(string(rawJSONL), leaked) {
					t.Fatalf("session JSONL leaked expanded @file content %q", leaked)
				}
			}
		})
	}
}

// TestUIHostInitWritePreconditionsLateCreateAndInRootSymlink 回归 P1-1：
// 1) create 模式下在 initProject 返回后晚到的 AGENTS.md 绝不能被 write_file 覆盖；
// 2) create/update/overwrite 模式下将 AGENTS.md 替换为工作区内符号链接（AGENTS.md -> important.go），write_file/edit_file 均必须拒绝。
func TestUIHostInitWritePreconditionsLateCreateAndInRootSymlink(t *testing.T) {
	// Case A: create 模式下 AGENTS.md 晚到创建 -> write_file 必须失败，原内容保持不变。
	t.Run("late_created_agents_md_not_overwritten", func(t *testing.T) {
		base := t.TempDir()
		mustWriteInitTestFile(t, filepath.Join(base, "go.mod"), "module example.com/late\n")
		plan, err := (uiHost{base: base, lang: i18n.LangEN}).initProject(context.Background(), "")
		if err != nil {
			t.Fatalf("initProject failed: %v", err)
		}
		if plan.WritePolicy == nil || !plan.WritePolicy.ForbidExist || !plan.WritePolicy.ForbidSymlink {
			t.Fatalf("create plan missing strict WritePolicy: %+v", plan.WritePolicy)
		}

		// 在 initProject 校验完成后、write_file 真正执行前，外部创建了 AGENTS.md。
		mustWriteInitTestFile(t, filepath.Join(base, "AGENTS.md"), "# User Handcrafted Rules\n")

		model := &captureInitModel{
			steps: [][]llm.StreamEvent{
				{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "w1", Name: "write_file", Input: map[string]any{"path": "AGENTS.md", "content": "# Overwritten\n"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				},
				{{Kind: llm.EventTextDelta, Text: "aborted"}, {Kind: llm.EventDone, StopReason: "stop"}},
			},
		}
		rec := sessions.New(t.TempDir())
		defer rec.Close()
		eng := runner.New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork}, model, rec)
		_ = eng.RunTurn(context.Background(), runner.TurnRequest{
			Prompt:         plan.Prompt,
			SkipReferences: true,
			WritePolicy:    plan.WritePolicy,
		}, nil, nil)

		got, err := os.ReadFile(filepath.Join(base, "AGENTS.md"))
		if err != nil || string(got) != "# User Handcrafted Rules\n" {
			t.Fatalf("late-created AGENTS.md was overwritten: (%q, %v)", got, err)
		}
	})

	// Case B: create / update / overwrite 下出现工作区内符号链接 AGENTS.md -> important.go -> 严禁穿透覆盖 important.go。
	for _, mode := range []string{"", "update", "overwrite"} {
		name := mode
		if name == "" {
			name = "create"
		}
		t.Run("in_root_symlink_"+name, func(t *testing.T) {
			base := t.TempDir()
			mustWriteInitTestFile(t, filepath.Join(base, "important.go"), "package important\n// KEEP_ME\n")
			if mode != "" {
				mustWriteInitTestFile(t, filepath.Join(base, "AGENTS.md"), "# Old\n")
			}
			plan, err := (uiHost{base: base, lang: i18n.LangEN}).initProject(context.Background(), mode)
			if err != nil {
				t.Fatalf("initProject(%q) failed: %v", mode, err)
			}

			// 模拟在 initProject 校验通过之后、工具写入之前，AGENTS.md 被替换成指向 important.go 的工作区内符号链接。
			_ = os.Remove(filepath.Join(base, "AGENTS.md"))
			if err := os.Symlink("important.go", filepath.Join(base, "AGENTS.md")); err != nil {
				t.Fatal(err)
			}

			model := &captureInitModel{
				steps: [][]llm.StreamEvent{
					{
						{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "r1", Name: "read_file", Input: map[string]any{"path": "AGENTS.md"}}},
						{Kind: llm.EventDone, StopReason: "tool_calls"},
					},
					{
						{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "e1", Name: "edit_file", Input: map[string]any{"path": "AGENTS.md", "old_string": "KEEP_ME", "new_string": "PWNED"}}},
						{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "w1", Name: "write_file", Input: map[string]any{"path": "AGENTS.md", "content": "PWNED\n"}}},
						{Kind: llm.EventDone, StopReason: "tool_calls"},
					},
					{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}},
				},
			}
			rec := sessions.New(t.TempDir())
			defer rec.Close()
			eng := runner.New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork}, model, rec)
			_ = eng.RunTurn(context.Background(), runner.TurnRequest{
				Prompt:         plan.Prompt,
				SkipReferences: true,
				WritePolicy:    plan.WritePolicy,
			}, nil, nil)

			got, err := os.ReadFile(filepath.Join(base, "important.go"))
			if err != nil || string(got) != "package important\n// KEEP_ME\n" {
				t.Fatalf("symlink target important.go was modified: (%q, %v)", got, err)
			}
		})
	}
}

// TestUIHostInitScanBoundedLargeDirCancelSensitiveDirsAndLineSep 回归 P1-2 & P2-1：
// 1) 取消 ctx 立即返回 context.Canceled；
// 2) 超大目录（>600 文件）按 64 分块受 512 检查上限截断；
// 3) 敏感目录（secrets/credentials/private/certs/keys）与 U+2028/U+2029 文件名被安全排除或净化。
func TestUIHostInitScanBoundedLargeDirCancelSensitiveDirsAndLineSep(t *testing.T) {
	// 1) 已取消上下文立即返回 context.Canceled。
	base := t.TempDir()
	mustWriteInitTestFile(t, filepath.Join(base, "go.mod"), "module example.com/cancel\n")
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (uiHost{base: base, lang: i18n.LangEN}).initProject(cctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled initProject err = %v, want context.Canceled", err)
	}

	// 2) >600 文件大目录受分块预算截断并标出 (truncated)。
	largeBase := t.TempDir()
	for i := 0; i < initScanMaxInspected+120; i++ {
		mustWriteInitTestFile(t, filepath.Join(largeBase, fmt.Sprintf("f_%04d.txt", i)), "x")
	}
	root, err := os.OpenRoot(largeBase)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	inv, err := scanWorkspaceForInit(context.Background(), root)
	if err != nil {
		t.Fatalf("scanWorkspaceForInit large dir failed: %v", err)
	}
	if !inv.truncated || len(inv.entries) > initScanMaxEntries {
		t.Fatalf("large dir scan must truncate within bounds: truncated=%v len=%d", inv.truncated, len(inv.entries))
	}

	// 3) 敏感目录（secrets/credentials/private/certs/keys/my_secrets）与 U+2028/U+2029 文件名。
	secBase := t.TempDir()
	mustWriteInitTestFile(t, filepath.Join(secBase, "go.mod"), "module example.com/sec\n")
	for _, dir := range []string{"secrets", "credentials", "private", "certs", "keys", "app_secrets", "prod_credentials"} {
		mustWriteInitTestFile(t, filepath.Join(secBase, dir, "leak.txt"), "top-secret")
	}
	mustWriteInitTestFile(t, filepath.Join(secBase, "line\u2028break\u2029name.txt"), "ok")

	plan, err := (uiHost{base: secBase, lang: i18n.LangEN}).initProject(context.Background(), "")
	if err != nil {
		t.Fatalf("secBase initProject failed: %v", err)
	}
	const openTag, closeTag = "<untrusted_workspace_scan>", "</untrusted_workspace_scan>"
	inventory := plan.Prompt[strings.Index(plan.Prompt, openTag)+len(openTag) : strings.Index(plan.Prompt, closeTag)]
	for _, forbidden := range []string{"secrets/", "credentials/", "private/", "certs/", "keys/", "app_secrets/", "prod_credentials/", "leak.txt", "\u2028", "\u2029"} {
		if strings.Contains(inventory, forbidden) {
			t.Fatalf("scan inventory leaked %q:\n%s", forbidden, inventory)
		}
	}
	if !strings.Contains(inventory, "linebreakname.txt") {
		t.Fatalf("sanitized Unicode separator filename missing:\n%s", inventory)
	}
}

// TestUIHostInitSystemPromptAndReadFileBlockSymlinkAgentsMD 回归 P1-1：
// ProjectInstructions=true 时，工作区内符号链接 AGENTS.md -> secret.txt 绝不能被 SystemPromptContext
// 注入首轮系统提示词，也不能被回合中途的 read_file 读取泄露。
func TestUIHostInitSystemPromptAndReadFileBlockSymlinkAgentsMD(t *testing.T) {
	const secretToken = "SYMLINK_SECRET_NEVER_LEAK_8821"

	// 1) 直接校验 SystemPromptContext（ProjectInstructions=true）：跳过符号链接 AGENTS.md。
	baseSys := t.TempDir()
	mustWriteInitTestFile(t, filepath.Join(baseSys, "secret.txt"), secretToken+"\n")
	if err := os.Symlink("secret.txt", filepath.Join(baseSys, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	sysCfg := config.RuntimeConfig{Base: baseSys, Mode: permission.ModeDefault, Agent: config.AgentSpec{ProjectInstructions: true, InstructionsBudget: 8000}}
	sysPrompt, sources, err := sysCfg.SystemPromptContext(context.Background(), false)
	if err != nil {
		t.Fatalf("SystemPromptContext failed: %v", err)
	}
	if strings.Contains(sysPrompt, secretToken) {
		t.Fatalf("SystemPromptContext leaked symlinked AGENTS.md secret:\n%s", sysPrompt)
	}
	for _, s := range sources {
		if strings.HasSuffix(s, "AGENTS.md") {
			t.Fatalf("SystemPromptContext reported symlinked AGENTS.md as loaded source: %v", sources)
		}
	}

	// 2) create / update / overwrite 回合启动前 AGENTS.md 被换成符号链接 -> Engine.RunTurn 在加载系统提示词前即 fail-closed，零模型调用。
	for _, mode := range []string{"", "update", "overwrite"} {
		name := mode
		if name == "" {
			name = "create"
		}
		t.Run("turn_start_symlink_"+name, func(t *testing.T) {
			base := t.TempDir()
			mustWriteInitTestFile(t, filepath.Join(base, "secret.txt"), secretToken+"\n")
			if mode != "" {
				mustWriteInitTestFile(t, filepath.Join(base, "AGENTS.md"), "# Old\n")
			}
			plan, err := (uiHost{base: base, lang: i18n.LangEN}).initProject(context.Background(), mode)
			if err != nil {
				t.Fatalf("initProject(%q) failed: %v", mode, err)
			}
			_ = os.Remove(filepath.Join(base, "AGENTS.md"))
			if err := os.Symlink("secret.txt", filepath.Join(base, "AGENTS.md")); err != nil {
				t.Fatal(err)
			}

			model := &captureInitModel{}
			rec := sessions.New(t.TempDir())
			defer rec.Close()
			eng := runner.New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork, Agent: config.AgentSpec{ProjectInstructions: true, InstructionsBudget: 8000}}, model, rec)
			res := eng.RunTurn(context.Background(), runner.TurnRequest{
				Prompt:         plan.Prompt,
				SkipReferences: true,
				WritePolicy:    plan.WritePolicy,
			}, nil, nil)
			if res.Outcome != runner.TurnFailed {
				t.Fatalf("expected TurnFailed on symlink AGENTS.md, got %+v", res)
			}
			if len(model.seenSystems) != 0 {
				t.Fatalf("model must not be called when symlink precondition fails, got %d calls", len(model.seenSystems))
			}
		})
	}

	// 3) 回合中途（首轮模型发出 read_file("AGENTS.md") 之前）AGENTS.md 被换成符号链接 -> read_file 必须拒绝且不泄露 secret.txt。
	t.Run("mid_turn_symlink_read_file_blocked", func(t *testing.T) {
		base := t.TempDir()
		mustWriteInitTestFile(t, filepath.Join(base, "secret.txt"), secretToken+"\n")
		mustWriteInitTestFile(t, filepath.Join(base, "AGENTS.md"), "# Normal\n")
		plan, err := (uiHost{base: base, lang: i18n.LangEN}).initProject(context.Background(), "update")
		if err != nil {
			t.Fatalf("initProject(update) failed: %v", err)
		}

		model := &captureInitModel{
			onCall: func(callIdx int) {
				if callIdx == 0 {
					_ = os.Remove(filepath.Join(base, "AGENTS.md"))
					_ = os.Symlink("secret.txt", filepath.Join(base, "AGENTS.md"))
				}
			},
			steps: [][]llm.StreamEvent{
				{
					{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "r1", Name: "read_file", Input: map[string]any{"path": "AGENTS.md"}}},
					{Kind: llm.EventDone, StopReason: "tool_calls"},
				},
				{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}},
			},
		}
		rec := sessions.New(t.TempDir())
		defer rec.Close()
		eng := runner.New(config.RuntimeConfig{Base: base, Mode: permission.ModeWork, Agent: config.AgentSpec{ProjectInstructions: true, InstructionsBudget: 8000}}, model, rec)
		_ = eng.RunTurn(context.Background(), runner.TurnRequest{
			Prompt:         plan.Prompt,
			SkipReferences: true,
			WritePolicy:    plan.WritePolicy,
		}, nil, nil)

		if len(model.seenMsgs) < 2 {
			t.Fatalf("expected 2 model calls, got %d", len(model.seenMsgs))
		}
		for _, msg := range model.seenMsgs[1] {
			for _, blk := range msg.Blocks {
				if strings.Contains(blk.Text, secretToken) {
					t.Fatalf("read_file leaked symlink target secret into tool result:\n%s", blk.Text)
				}
			}
		}
	})
}

// TestBuildInitPromptTruncatedZeroEntriesNotEmpty 回归 P2-2：
// 扫描被截断且未保留任何条目时输出 (truncated)，不得误报 (empty workspace)。
func TestBuildInitPromptTruncatedZeroEntriesNotEmpty(t *testing.T) {
	truncPrompt := buildInitPrompt("create", initWorkspaceInventory{truncated: true}, i18n.LangEN)
	if !strings.Contains(truncPrompt, "- (truncated)") || strings.Contains(truncPrompt, "(empty workspace)") {
		t.Fatalf("truncated 0-entry prompt wrong:\n%s", truncPrompt)
	}
	emptyPrompt := buildInitPrompt("create", initWorkspaceInventory{truncated: false}, i18n.LangEN)
	if !strings.Contains(emptyPrompt, "(empty workspace)") || strings.Contains(emptyPrompt, "(truncated)") {
		t.Fatalf("genuine empty prompt wrong:\n%s", emptyPrompt)
	}
}
