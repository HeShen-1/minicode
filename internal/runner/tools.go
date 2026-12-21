package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/textcut"
	"github.com/HeShen-1/minicode/internal/tools"
)

func (e *Engine) setupGates(t *turn) {
	if e.gate == nil {
		e.gate = permission.NewGate(e.cfg.Mode, e.cfg.Rules, nil, nil)
		t.configureWorkspace(e.gate)
		if e.cfg.CommandCeiling != "" {
			e.ceiling = permission.NewGate(e.cfg.CommandCeiling, e.cfg.Rules, nil, nil)
			t.configureWorkspace(e.ceiling)
		}
	}
	for _, gate := range []*permission.Gate{e.gate, e.ceiling} {
		if gate == nil {
			continue
		}
		gate.SetPromptV2(t.promptForGate())
		gate.SetAudit(t.permissionAudit)
	}
}

func (t *turn) configureWorkspace(gate *permission.Gate) {
	if err := gate.SetWorkspace(t.engine.cfg.Base, ""); err != nil {
		t.publish(Event{Kind: EventStatus, Status: "workspace grants unavailable: " + err.Error()})
	}
	gate.ResetSessionGrants(t.result.SessionID)
}

func (t *turn) promptForGate() permission.PromptDecisionFunc {
	if t.prompt == nil {
		return nil
	}
	return func(ctx context.Context, req permission.PromptRequest) (permission.AskResponse, error) {
		t.promptMu.Lock()
		defer t.promptMu.Unlock()
		if ctx.Err() != nil {
			return permission.AskResponse{}, ctx.Err()
		}
		return t.prompt(ctx, req)
	}
}

func (t *turn) registry(command *tools.CommandRunner) *tools.Registry {
	e := t.engine
	base := e.cfg.Base
	commandTool := command.NewTool(base, e.gate)
	if e.ceiling != nil && e.cfg.Mode != e.cfg.CommandCeiling {
		restricted := command.NewTool(base, e.ceiling)
		commandTool.Run = func(ctx context.Context, args map[string]any) (string, bool) {
			// 不受信任的 plan 覆盖须同时满足 plan 只读政策和原档位的授权。
			input, _ := args["command"].(string)
			req := permission.Request{Tool: commandTool.Name, Action: permission.ActionExecute, Command: input}
			if d, reason, _ := e.gate.CheckV2(ctx, req); d != permission.Allow {
				return reason, true
			}
			return restricted.Run(ctx, args)
		}
	}
	registry := []tools.Tool{
		tools.NewReadFileTracked(base, e.gate, e.reads), tools.NewWriteFile(base, e.gate),
		tools.NewEditFile(base, e.gate, e.reads), tools.NewGlob(base, e.gate), tools.NewGrep(base, e.gate), commandTool,
		command.NewOutputTool(), command.NewListTool(),
	}
	if e.cfg.WebFetch.Enabled {
		registry = append(registry, tools.NewWebFetch(e.gate, e.cfg.WebFetch))
	}
	// 内置 task 子代理工具必须在 MCP 工具之前注册，防止外部 MCP 工具遮蔽 task。
	registry = append(registry, t.taskTool())
	registry = t.appendUniqueMCPTools(registry, t.mcpTools())
	for i := range registry {
		registry[i] = t.observeTool(registry[i])
	}
	return tools.NewRegistry(registry...)
}

// appendUniqueMCPTools 保证内置工具名先入表，拒绝任何覆盖内置工具或重复命名的 MCP 工具。
func (t *turn) appendUniqueMCPTools(base []tools.Tool, extra []tools.Tool) []tools.Tool {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[string]struct{}, len(base)+len(extra))
	for _, tool := range base {
		seen[tool.Name] = struct{}{}
	}
	for _, tool := range extra {
		if tool.Name == "" {
			continue
		}
		if _, dup := seen[tool.Name]; dup {
			t.publish(Event{
				Kind:   EventStatus,
				Status: fmt.Sprintf("skipped conflicting MCP tool %q", cleanToolText(tool.Name, 128, false)),
			})
			continue
		}
		seen[tool.Name] = struct{}{}
		base = append(base, tool)
	}
	return base
}

func (t *turn) permissionAudit(a permission.PermissionAudit) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.permissions[a.CallID] = a
}

func (t *turn) ToolEvent(ev agent.ToolEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := invocation(ev.ToolName, ev.Input)
	uiCallID := t.uiCallIDForLocked(key, ev.CallID)
	event := &ToolEvent{CallID: uiCallID, Name: ev.ToolName}
	if ev.FinishedAt.IsZero() {
		event.Text = toolTarget(ev.ToolName, ev.Input)
		t.send(Event{Kind: EventToolStart, Tool: event})
		t.markToolStartedLocked(key)
		return
	}

	a, authorized := t.permissions[ev.CallID]
	delete(t.permissions, ev.CallID)
	status := sessions.ToolOK
	switch {
	case ev.Interrupted:
		status = sessions.ToolInterrupted
	case a.Decision == permission.Deny:
		status = sessions.ToolDenied
		if t.prompt == nil && t.denied == "" {
			t.denied = fmt.Sprintf("permission denied for %s (%s)", ev.ToolName, ev.CallID)
		}
	case ev.IsError:
		status = sessions.ToolFailed
	}
	row := sessions.ToolAuditEvent{
		AuditPosition: t.position, CallID: ev.CallID, ToolName: ev.ToolName,
		RedactedArgs: redactedArgs(ev.Input), StartedAt: ev.StartedAt, FinishedAt: ev.FinishedAt,
		DurationMS: ev.DurationMS, TerminalStatus: status, RawBytes: ev.RawBytes, RawBytesKnown: ev.StartedAt != nil,
		TruncatedBytes: ev.TruncatedBytes, PreviewBytes: ev.PreviewBytes, PermissionMode: string(t.engine.cfg.Mode),
	}
	if authorized {
		row.MatchedRule = a.Response.RuleSummary
		if row.MatchedRule == "" {
			row.MatchedRule = a.Reason
		}
		row.GrantScope, row.Persisted, row.PersistErr = string(a.Response.Decision), a.Response.Persisted, a.Response.PersistErr
	}
	if status == sessions.ToolDenied {
		row.StartedAt, row.DurationMS, row.RawBytes, row.RawBytesKnown = nil, 0, 0, true
		row.GrantScope = string(permission.OutcomeDeny)
	}
	t.engine.rec.ToolAudit(row)
	if ev.ToolName == "run_command" && status == sessions.ToolOK {
		t.markCheckpointCommandLocked()
	}
	event.Status = status
	details := t.toolDetails[key]
	delete(t.toolDetails, key)
	event.Text, event.Diff = details.text, details.diff
	if event.Text == "" && status != sessions.ToolOK {
		event.Text = cleanToolText(a.Reason, 768, true)
	}
	t.markToolFinishedLocked(key)
	delete(t.toolUICallIDs, key)
	t.send(Event{Kind: EventToolFinish, Tool: event})
}

func redactedArgs(args map[string]any) map[string]any {
	redacted := make(map[string]any, len(args))
	for key := range args {
		redacted[key] = "[redacted]"
	}
	return redacted
}

func (t *turn) recordSkippedTool(call llm.ToolCall, status sessions.ToolTerminalStatus) {
	t.mu.Lock()
	pos := t.position
	key := invocation(call.Name, call.Input)
	uiCallID := t.uiCallIDForLocked(key, call.ID)
	delete(t.toolUICallIDs, key)
	delete(t.toolLifecycle, key)
	t.mu.Unlock()
	row := sessions.ToolAuditEvent{AuditPosition: pos, CallID: call.ID, ToolName: call.Name,
		RedactedArgs: redactedArgs(call.Input), FinishedAt: time.Now(), PermissionMode: string(t.engine.cfg.Mode), TerminalStatus: status}
	t.engine.rec.ToolAudit(row)
	t.publish(Event{Kind: EventToolFinish, Tool: &ToolEvent{CallID: uiCallID, Name: row.ToolName, Status: status}})
}

type toolInvocation struct {
	name string
	args uintptr
}

type toolDetails struct {
	text string
	diff *SemanticDiff
}

// Agent 以同一参数 map 调用工具和发布事件，使用 map 身份关联并发输出。
func invocation(name string, args map[string]any) toolInvocation {
	return toolInvocation{name: name, args: reflect.ValueOf(args).Pointer()}
}

func (t *turn) observeTool(tool tools.Tool) tools.Tool {
	run := tool.Run
	tool.Run = func(ctx context.Context, args map[string]any) (string, bool) {
		ctx = tools.WithWriteTargetPolicy(ctx, t.writePolicy)
		var details toolDetails
		var root *os.Root
		var path, before string
		var taskSlot *taskSummarySlot
		if tool.Name == "task" {
			taskSlot = &taskSummarySlot{inv: invocation(tool.Name, args)}
			ctx = withTaskSummarySlot(ctx, taskSlot)
		}
		if tool.Action == permission.ActionWrite {
			t.writeMu.Lock()
			defer t.writeMu.Unlock()
			ctx = tools.WithWriteObserver(ctx, t.recordWriteSnapshot)
			target, _ := args["path"].(string)
			if abs, err := tools.ResolveIn(t.engine.cfg.Base, target); err == nil {
				if relative, err := filepath.Rel(t.engine.cfg.Base, abs); err == nil {
					root, _ = os.OpenRoot(t.engine.cfg.Base)
					if root != nil {
						defer root.Close()
						before, err = readWorkspaceText(root, relative)
						if err == nil || os.IsNotExist(err) {
							path = relative
						}
					}
				}
			}
		}
		out, failed := run(ctx, args)
		if tool.Name == "task" {
			if summary, ok := taskSlot.take(); ok {
				details.text = formatTaskSummary(summary, out, failed)
			} else if failed {
				details.text = taskSnippet(out, 160)
			}
		} else {
			if tool.Name == "web_fetch" && !failed {
				details.text = toolTarget(tool.Name, args)
			}
			if failed || tool.Name == "run_command" {
				details.text = cleanToolText(out, 768, true)
			}
		}
		if !failed && path != "" {
			if after, err := readWorkspaceText(root, path); err == nil && before != after {
				lines, stats := diff.ParseWithStats(before, after)
				orderDiffChanges(lines)
				for i := range lines {
					lines[i].Text = cleanToolText(lines[i].Text, maxWorkspaceText, true)
				}
				details.diff = &SemanticDiff{Path: path, Lines: lines, Stats: stats}
			}
		}
		t.storeToolDetails(tool.Name, args, details)
		return out, failed
	}
	if rich := tool.RunRich; rich != nil {
		tool.RunRich = func(ctx context.Context, args map[string]any) ([]llm.Block, bool) {
			ctx = tools.WithWriteTargetPolicy(ctx, t.writePolicy)
			blocks, failed := rich(ctx, args)
			if failed && len(blocks) > 0 {
				t.storeToolDetails(tool.Name, args, toolDetails{text: cleanToolText(blocks[0].Text, 768, true)})
			}
			return blocks, failed
		}
	}
	return tool
}

// LCS 的回溯顺序可能先增后删。在连续变更段内，统一按 unified diff 顺序输出。
func orderDiffChanges(lines []diff.Line) {
	isChange := func(k byte) bool { return k == '+' || k == '-' }
	for start := 0; start < len(lines); {
		if !isChange(lines[start].Kind) {
			start++
			continue
		}
		end := start + 1
		for end < len(lines) && isChange(lines[end].Kind) {
			end++
		}
		slices.SortStableFunc(lines[start:end], func(a, b diff.Line) int { return int(b.Kind) - int(a.Kind) })
		start = end
	}
}

func (t *turn) storeToolDetails(name string, args map[string]any, details toolDetails) {
	if details.text == "" && details.diff == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.toolDetails[invocation(name, args)] = details
}

func toolTarget(name string, args map[string]any) string {
	var key string
	switch name {
	case "read_file", "write_file", "edit_file":
		key = "path"
	case "glob", "grep":
		key = "pattern"
	case "web_fetch":
		raw, _ := args["url"].(string)
		return cleanToolText(tools.WebFetchTarget(raw), 256, false)
	case "run_command":
		key = "command"
	case "task":
		raw, _ := args["prompt"].(string)
		return taskSnippet(raw, 80)
	}
	text, _ := args[key].(string)
	return cleanToolText(text, 256, false)
}

func cleanToolText(text string, limit int, multiline bool) string {
	clean := strings.Map(func(r rune) rune {
		if multiline && (r == '\n' || r == '\t') {
			return r
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, textcut.Cut(text, limit))
	return clean
}
