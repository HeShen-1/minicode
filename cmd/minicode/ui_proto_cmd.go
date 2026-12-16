// minicode ui-proto：独立实验入口，用来在真实终端与 PTY 中验收
// Bubble Tea v2 主屏流式 TUI 与双语 i18n（蓝图 §5.2）。
package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/ui"
)

func newUIProtoCmd() *cobra.Command {
	var (
		demoFlag  bool
		waitFlag  bool
		langFlag  string
		modeFlag  string
		stepDelay time.Duration
	)
	cmd := &cobra.Command{
		Use:   "ui-proto",
		Short: "Experimental Bubble Tea v2 primary-screen TUI prototype",
		RunE: func(cmd *cobra.Command, args []string) error {
			lang, err := i18n.ParseLang(langFlag)
			if err != nil {
				return err
			}
			mode, err := permission.ParseMode(modeFlag)
			if err != nil {
				return err
			}
			cwd, _ := os.Getwd()
			gate := permission.NewGate(mode, permission.Rules{}, nil, nil)
			dr := &demoRunner{step: stepDelay}
			activeModel := "proto-demo"
			initialPrompt := ""
			if demoFlag && !waitFlag {
				initialPrompt = "demo"
			}
			return ui.Run(cmd.Context(), ui.Options{
				Runner:        dr,
				SessionID:     "proto-demo-session",
				ModelName:     activeModel,
				Mode:          mode,
				Gate:          gate,
				WorkDir:       cwd,
				Lang:          lang,
				Input:         os.Stdin,
				Output:        os.Stdout,
				InitialPrompt: initialPrompt,
				IsDark:        true,
				QueryTheme:    true,
				ListFiles: func(ctx context.Context) ([]string, error) {
					return demoListFiles(ctx, cwd), nil
				},
				Hooks: ui.HostHooks{
					OnNew: func(context.Context) (string, error) {
						dr.turnCount = 0
						gate.ResetSessionGrants("proto-demo-session")
						return "Demo conversation and session grants reset.", nil
					},
					OnResume: func(_ context.Context, target string) (string, error) {
						if target == "" {
							target = "proto-demo-session"
						}
						return fmt.Sprintf("Resumed session %s (demo).", target), nil
					},
					OnModel: func(_ context.Context, name string) (string, string, error) {
						if name == "" {
							return activeModel, fmt.Sprintf("Active model: %s (demo)", activeModel), nil
						}
						activeModel = name
						return activeModel, fmt.Sprintf("Switched model to %s (demo).", activeModel), nil
					},
					OnCompact: func(context.Context) (string, error) {
						return "Compacted context: 1240 -> 420 tokens (demo).", nil
					},
					OnMode: func(_ context.Context, raw string) (string, string, error) {
						if raw == "" {
							return string(gate.Mode()), fmt.Sprintf("Current mode: %s", gate.Mode()), nil
						}
						parsed, parseErr := permission.ParseMode(raw)
						if parseErr != nil {
							return "", "", parseErr
						}
						gate.SetMode(parsed)
						return string(parsed), fmt.Sprintf("Mode switched to %s.", parsed), nil
					},
					OnMCP: func(context.Context) (string, error) {
						return "MCP servers: none configured (demo).", nil
					},
					OnInspect: func(_ context.Context, args string) (string, error) {
						turn := max(1, dr.turnCount)
						if args != "" {
							return fmt.Sprintf("inspect (%s): model=%s · mode=%s · usage=1240/380 tok", args, activeModel, gate.Mode()), nil
						}
						return fmt.Sprintf("inspect turn=%d · model=%s · mode=%s · usage=1240/380 tok · tools=4", turn, activeModel, gate.Mode()), nil
					},
				},
			})
		},
	}
	cmd.Flags().BoolVar(&demoFlag, "demo", false, "Run built-in deterministic scripted demo scenarios")
	cmd.Flags().BoolVar(&waitFlag, "wait", false, "Wait for interactive input instead of auto-starting demo")
	cmd.Flags().StringVar(&langFlag, "lang", string(i18n.LangEN), "UI language: en|zh")
	cmd.Flags().StringVar(&modeFlag, "mode", string(permission.ModeDefault), "Permission mode: default|work|plan|yolo")
	cmd.Flags().DurationVar(&stepDelay, "step-delay", 45*time.Millisecond, "Pacing delay between scripted demo events")
	return cmd
}

// demoRunner 提供离线、确定性的脚本化 Runner，覆盖流式文本、Markdown、并发同名工具、
// 有界内联 Diff、4 态权限审批、长输出截断与 Esc 立即中断等验收路径。
type demoRunner struct {
	step      time.Duration
	turnCount int
}

func (d *demoRunner) RunTurn(ctx context.Context, req runner.TurnRequest, prompt runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
	d.turnCount++
	key := strings.ToLower(strings.TrimSpace(req.Prompt))
	switch {
	case key == "cancel" || key == "slow":
		return d.runCancelScenario(ctx, req, emit)
	case key == "numbered":
		return d.runNumberedScenario(ctx, req, emit)
	case key == "cjk" || key == "unicode":
		return d.runUnicodeScenario(ctx, req, emit)
	case key == "approve" || key == "compound":
		return d.runApprovalScenario(ctx, req, prompt, emit)
	default:
		return d.runFullDemoScenario(ctx, req, prompt, emit)
	}
}

func (d *demoRunner) sleep(ctx context.Context, mult int) bool {
	delay := d.step * time.Duration(mult)
	if delay <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (d *demoRunner) runFullDemoScenario(ctx context.Context, req runner.TurnRequest, prompt runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
	emit(runner.Event{Kind: runner.EventStatus, Status: "thinking"})

	// 1) 流式正文 + Markdown 标题/行内代码/代码块/表格（含中文与宽字符）
	intro := strings.Join([]string{
		"# M2 Primary-Screen Streaming TUI",
		"",
		"## Architecture & Interaction",
		"",
		"Streaming prose stays bounded at the bottom while finalized blocks commit **once** to native scrollback (`tea.Println`). 支持中文宽字符与 emoji 🚀。",
		"",
		"| Component | Status | Notes |",
		"| --- | --- | --- |",
		"| Stream | Ready | Single ordered writer |",
		"| Approval | 4-state | Preserves draft verbatim |",
		"| @file Picker | Ready | Fuzzy match + Tab/Enter |",
		"",
		"```go",
		"func commitOnce(block string) tea.Cmd {",
		"    return tea.Println(block)",
		"}",
		"```",
	}, "\n")
	if !d.streamBlock(ctx, "blk_intro", intro, emit) {
		return d.interrupted(req, emit)
	}

	// 2) 并发同名 Read 工具：按 CallID 独立更新与收口，绝不串台
	emit(runner.Event{Kind: runner.EventToolStart, Tool: &runner.ToolEvent{CallID: "call_read_1", Name: "read_file", Text: "internal/agent/agent.go"}})
	emit(runner.Event{Kind: runner.EventToolStart, Tool: &runner.ToolEvent{CallID: "call_read_2", Name: "read_file", Text: "internal/runner/contract.go"}})
	if !d.sleep(ctx, 2) {
		return d.interrupted(req, emit)
	}
	emit(runner.Event{Kind: runner.EventToolProgress, Tool: &runner.ToolEvent{CallID: "call_read_2", Name: "read_file", Text: "internal/runner/contract.go (97 lines)"}})
	emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{CallID: "call_read_2", Name: "read_file", Text: "internal/runner/contract.go", Status: sessions.ToolOK}})
	if !d.sleep(ctx, 2) {
		return d.interrupted(req, emit)
	}
	emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{CallID: "call_read_1", Name: "read_file", Text: "internal/agent/agent.go", Status: sessions.ToolOK}})

	// 3) Edit 工具 + 有界红绿内联 Diff（附超长隐藏提示）
	oldCode, newCode := sampleDiffPair()
	dLines, dStats := diff.ParseWithStats(oldCode, newCode)
	emit(runner.Event{Kind: runner.EventToolStart, Tool: &runner.ToolEvent{CallID: "call_edit_1", Name: "edit_file", Text: "internal/ui/model.go"}})
	if !d.sleep(ctx, 2) {
		return d.interrupted(req, emit)
	}
	emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{
		CallID: "call_edit_1",
		Name:   "edit_file",
		Status: sessions.ToolOK,
		Diff:   &runner.SemanticDiff{Path: "internal/ui/model.go", Lines: dLines, Stats: dStats},
	}})

	// 4) 4 态权限审批（可记忆命令）+ 长输出截断预览
	if prompt != nil {
		emit(runner.Event{Kind: runner.EventToolStart, Tool: &runner.ToolEvent{CallID: "call_bash_1", Name: "run_command", Text: "go test ./internal/ui/..."}})
		resp, err := prompt(ctx, permission.PromptRequest{
			SessionID: req.SessionID,
			CallID:    "call_bash_1",
			Request: permission.Request{
				Tool:    "run_command",
				Action:  permission.ActionExecute,
				Command: "go test ./internal/ui/...",
			},
			Reason: "Run UI unit tests in default mode",
		})
		if err != nil || ctx.Err() != nil {
			emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{CallID: "call_bash_1", Name: "run_command", Text: "go test ./internal/ui/...", Status: sessions.ToolInterrupted}})
			return d.interrupted(req, emit)
		}
		if resp.Decision == permission.OutcomeDeny {
			emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{
				CallID: "call_bash_1",
				Name:   "run_command",
				Text:   "go test ./internal/ui/...\ndenied by user",
				Status: sessions.ToolDenied,
			}})
		} else {
			longOut := strings.Join([]string{
				"go test ./internal/ui/...",
				"decision: " + string(resp.Decision),
				"=== RUN   TestSanitizeControlChars",
				"--- PASS: TestSanitizeControlChars (0.00s)",
				"=== RUN   TestApprovalDraftPreserved",
				"--- PASS: TestApprovalDraftPreserved (0.00s)",
				"=== RUN   TestEscPriorityAndCancel",
				"--- PASS: TestEscPriorityAndCancel (0.00s)",
				"=== RUN   TestScrollbackNoDuplicateLines",
				"--- PASS: TestScrollbackNoDuplicateLines (0.00s)",
				"PASS ok github.com/HeShen-1/minicode/internal/ui 0.04s",
			}, "\n")
			emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{
				CallID: "call_bash_1",
				Name:   "run_command",
				Text:   longOut,
				Status: sessions.ToolOK,
			}})
		}
	}

	// 5) 收尾提示：告知用户后续可尝试的交互命令与 @file 补全
	outro := "Demo turn complete. Try typing `@model` (`@file` picker), queuing a message while running (`slow`), `compound`, `numbered`, `cjk`, `/mode plan`, `/model claude-sonnet`, `/inspect`, `/lang zh`, `/help`, or `/exit`."
	if !d.streamBlock(ctx, "blk_outro", outro, emit) {
		return d.interrupted(req, emit)
	}

	usage := llm.Usage{Input: 1240, Output: 380}
	emit(runner.Event{Kind: runner.EventUsage, Usage: usage})
	res := runner.TurnResult{SessionID: req.SessionID, Answer: outro, Usage: usage, Outcome: runner.TurnOK}
	emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
	return res
}

func (d *demoRunner) runCancelScenario(ctx context.Context, req runner.TurnRequest, emit runner.EventFunc) runner.TurnResult {
	emit(runner.Event{Kind: runner.EventStatus, Status: "running"})
	emit(runner.Event{Kind: runner.EventToolStart, Tool: &runner.ToolEvent{CallID: "call_slow_1", Name: "run_command", Text: "go test -race ./..."}})
	for i := 1; i <= 40; i++ {
		emit(runner.Event{Kind: runner.EventTextDelta, BlockID: "blk_slow", Text: fmt.Sprintf("streaming chunk %02d...\n", i)})
		if !d.sleep(ctx, 3) {
			emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{
				CallID: "call_slow_1",
				Name:   "run_command",
				Text:   "go test -race ./...",
				Status: sessions.ToolInterrupted,
			}})
			return d.interrupted(req, emit)
		}
	}
	emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{CallID: "call_slow_1", Name: "run_command", Text: "go test -race ./...", Status: sessions.ToolOK}})
	emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: "blk_slow", Text: "Completed slow run without interruption."})
	res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
	emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
	return res
}

func (d *demoRunner) runNumberedScenario(ctx context.Context, req runner.TurnRequest, emit runner.EventFunc) runner.TurnResult {
	for i := 1; i <= 40; i++ {
		if ctx.Err() != nil {
			return d.interrupted(req, emit)
		}
		emit(runner.Event{
			Kind:    runner.EventTextFinalized,
			BlockID: fmt.Sprintf("num_%03d", i),
			Text:    fmt.Sprintf("SCROLL-%03d verified primary-screen line", i),
		})
	}
	res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
	emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
	return res
}

func (d *demoRunner) runUnicodeScenario(ctx context.Context, req runner.TurnRequest, emit runner.EventFunc) runner.TurnResult {
	text := strings.Join([]string{
		"### 宽字符与多屏输出测试 🧪✨",
		"",
		"这是一段包含中文全角标点（，。！？）、English identifiers、`inline_code` 与 🚀 Emoji 的自动折行测试，在 40×16 窄屏下也应保持清晰不残行。",
		"",
		"```text",
		strings.Repeat("long_unbroken_token_0123456789_", 4),
		"```",
	}, "\n")
	if !d.streamBlock(ctx, "blk_cjk", text, emit) {
		return d.interrupted(req, emit)
	}
	oldCode, newCode := sampleDiffPair()
	dLines, dStats := diff.ParseWithStats(oldCode, newCode)
	emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{
		CallID: "call_cjk_diff",
		Name:   "edit_file",
		Status: sessions.ToolOK,
		Diff:   &runner.SemanticDiff{Path: "docs/中文说明.md", Lines: dLines, Stats: dStats},
	}})
	res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
	emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
	return res
}

func (d *demoRunner) runApprovalScenario(ctx context.Context, req runner.TurnRequest, prompt runner.PromptFunc, emit runner.EventFunc) runner.TurnResult {
	if prompt == nil {
		res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnPermissionDenied}
		emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
		return res
	}
	cmdStr := "go test ./... | tee /tmp/out.log"
	emit(runner.Event{Kind: runner.EventToolStart, Tool: &runner.ToolEvent{CallID: "call_compound_1", Name: "run_command", Text: cmdStr}})
	resp, err := prompt(ctx, permission.PromptRequest{
		SessionID: req.SessionID,
		CallID:    "call_compound_1",
		Request: permission.Request{
			Tool:    "run_command",
			Action:  permission.ActionExecute,
			Command: cmdStr,
		},
		Reason: "Pipeline command cannot be remembered",
	})
	if err != nil || ctx.Err() != nil {
		return d.interrupted(req, emit)
	}
	st := sessions.ToolOK
	if resp.Decision == permission.OutcomeDeny {
		st = sessions.ToolDenied
	}
	emit(runner.Event{Kind: runner.EventToolFinish, Tool: &runner.ToolEvent{
		CallID: "call_compound_1",
		Name:   "run_command",
		Text:   fmt.Sprintf("%s\ndecision=%s", cmdStr, resp.Decision),
		Status: st,
	}})
	res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnOK}
	emit(runner.Event{Kind: runner.EventTurnFinished, Result: &res})
	return res
}

func (d *demoRunner) streamBlock(ctx context.Context, blockID, text string, emit runner.EventFunc) bool {
	runes := []rune(text)
	const step = 18
	for i := 0; i < len(runes); i += step {
		end := min(i+step, len(runes))
		emit(runner.Event{Kind: runner.EventTextDelta, BlockID: blockID, Text: string(runes[i:end])})
		if !d.sleep(ctx, 1) {
			return false
		}
	}
	emit(runner.Event{Kind: runner.EventTextFinalized, BlockID: blockID, Text: text})
	return true
}

func (d *demoRunner) interrupted(req runner.TurnRequest, emit runner.EventFunc) runner.TurnResult {
	res := runner.TurnResult{SessionID: req.SessionID, Outcome: runner.TurnInterrupted, Err: context.Canceled}
	emit(runner.Event{Kind: runner.EventTurnInterrupted, Result: &res})
	return res
}

func sampleDiffPair() (string, string) {
	oldLines := []string{
		"package ui",
		"",
		"func renderFrame(w int) string {",
		"\tuseAltScreen := true",
		"\treturn legacyBox(w, useAltScreen)",
		"}",
		"",
		"func streamPolicy() []string {",
		"\treturn []string{",
	}
	newLines := []string{
		"package ui",
		"",
		"func renderFrame(w int) string {",
		"\tuseAltScreen := false",
		"\treturn boundedInlineView(w, useAltScreen)",
		"}",
		"",
		"func streamPolicy() []string {",
		"\treturn []string{",
	}
	for i := 1; i <= 14; i++ {
		oldLines = append(oldLines, fmt.Sprintf("\t\t\"legacy-rule-%02d\",", i))
		newLines = append(newLines, fmt.Sprintf("\t\t\"primary-screen-rule-%02d\",", i))
	}
	oldLines = append(oldLines, "\t}", "}")
	newLines = append(newLines, "\t}", "}")
	return strings.Join(oldLines, "\n") + "\n", strings.Join(newLines, "\n") + "\n"
}

func demoListFiles(ctx context.Context, root string) []string {
	var files []string
	if root != "" {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if name == ".git" || name == "vendor" || name == "bin" || name == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if rel, relErr := filepath.Rel(root, path); relErr == nil {
				files = append(files, filepath.ToSlash(rel))
			}
			if len(files) >= 300 {
				return fs.SkipAll
			}
			return nil
		})
	}
	if len(files) > 0 {
		return files
	}
	return []string{
		"cmd/minicode/main.go",
		"cmd/minicode/ui_proto_cmd.go",
		"internal/agent/agent.go",
		"internal/i18n/i18n.go",
		"internal/permission/gate.go",
		"internal/runner/contract.go",
		"internal/ui/atpicker.go",
		"internal/ui/commands.go",
		"internal/ui/markdown.go",
		"internal/ui/model.go",
		"internal/ui/render.go",
		"internal/ui/view.go",
	}
}
