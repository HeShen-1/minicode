package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

func (e *Engine) setupGates(t *turn) {
	if e.gate == nil {
		e.gate = permission.NewGate(e.cfg.Mode, e.cfg.Rules, nil, nil)
		t.configureWorkspace(e.gate)
		if e.cfg.CommandCeiling != "" && e.cfg.CommandCeiling != e.cfg.Mode {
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
	reads := tools.NewReadTracker()
	commandTool := command.NewTool(base, e.gate)
	if e.ceiling != nil {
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
	return tools.NewRegistry(
		tools.NewReadFileTracked(base, e.gate, reads), tools.NewWriteFile(base, e.gate),
		tools.NewEditFile(base, e.gate, reads), tools.NewGlob(base, e.gate), tools.NewGrep(base, e.gate), commandTool,
		command.NewOutputTool(), command.NewListTool(),
	)
}

func (t *turn) permissionAudit(a permission.PermissionAudit) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.permissions[a.CallID] = a
}

func (t *turn) ToolEvent(ev agent.ToolEvent) {
	t.mu.Lock()
	defer t.mu.Unlock()
	event := &ToolEvent{CallID: ev.CallID, Name: ev.ToolName}
	if ev.FinishedAt.IsZero() {
		t.send(Event{Kind: EventToolStart, Tool: event})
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
	event.Status = status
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
	row := sessions.ToolAuditEvent{AuditPosition: t.position, CallID: call.ID, ToolName: call.Name,
		RedactedArgs: redactedArgs(call.Input), FinishedAt: time.Now(), PermissionMode: string(t.engine.cfg.Mode), TerminalStatus: status}
	t.engine.rec.ToolAudit(row)
	t.publish(Event{Kind: EventToolFinish, Tool: &ToolEvent{CallID: row.CallID, Name: row.ToolName, Status: status}})
}
