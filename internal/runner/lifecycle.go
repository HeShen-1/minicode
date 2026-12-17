package runner

import (
	"context"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

func (e *Engine) Reset() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rec.Reset()
	e.messages, e.userTurn, e.manualAttempts = nil, 0, 0
	e.resumed, e.resumeWarnings = false, nil
	e.reads.Reset()
	e.clearCheckpoints()
	e.resetSessionState("", llm.Usage{})
}

// Close 等待已取消的回合退出并写完审计记录，再释放会话文件。
func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rec.Close()
}

func (e *Engine) Resume(sessionID string) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s, err := e.rec.ResumeAdopted(e.cfg.Base, sessionID)
	if err != nil {
		return 0, err
	}
	e.messages, e.userTurn, e.manualAttempts = s.Messages, s.UserTurns, s.ManualAttempts
	e.resumed, e.resumeWarnings = true, s.Warnings
	e.reads.Reset()
	e.clearCheckpoints()
	for abs := range s.ResolveReadPaths(func(path string) (string, error) {
		return tools.ResolveIn(e.cfg.Base, path)
	}) {
		e.reads.Mark(abs)
	}
	e.resetSessionState(strings.TrimSuffix(filepath.Base(e.rec.Path()), ".jsonl"), s.Usage)
	return len(e.messages), nil
}

func (e *Engine) resetSessionState(id string, usage llm.Usage) {
	for _, gate := range []*permission.Gate{e.gate, e.ceiling} {
		if gate != nil {
			gate.ResetSessionGrants(id)
		}
	}
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	e.sessionID, e.usage = id, usage
}

func (e *Engine) SetMode(mode permission.Mode) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	e.cfg.Mode = mode
	if e.gate != nil {
		e.gate.SetMode(mode)
	}
}

// SetModel changes the provider selection for the active workspace and session.
func (e *Engine) SetModel(cfg config.RuntimeConfig, model llm.LanguageModel) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	e.cfg.Selection, e.model = cfg.Selection, model
	e.cfg.ProviderAliases = slices.Clone(cfg.ProviderAliases)
	e.cfg.ProviderChoices = cloneProviderChoices(cfg.ProviderChoices)
}

// SetEffort 校验并更新当前会话的思考强度档位，后续回合生效；非法值保持原状态不变。
func (e *Engine) SetEffort(level string) (string, error) {
	normalized, err := config.ParseEffort(level)
	if err != nil {
		return "", err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stateMu.Lock()
	defer e.stateMu.Unlock()
	e.cfg.Effort = normalized
	return normalized, nil
}

func (e *Engine) Compact(ctx context.Context) (*sessions.CompactionAuditEvent, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	system, sources, err := e.cfg.SystemPromptContext(ctx, true)
	if err != nil {
		return nil, err
	}
	var audit *sessions.CompactionAuditEvent
	t := &turn{engine: e, result: &TurnResult{}, instructionSources: sources, compacting: true,
		position: sessions.AuditPosition{SessionID: e.SessionID(), UserTurn: e.userTurn, Attempt: e.manualAttempts},
		emit: func(ev Event) {
			if ev.Kind == EventCompaction {
				audit = ev.Compaction
			}
		}}
	c := newCompactor(t)
	budget := c.budget
	budget.System = system
	history.CompactNow(c.observe(history.WithContextBudget(ctx, budget)), turnModel{t}, &e.messages, io.Discard, e.rec)
	e.manualAttempts = t.position.Attempt
	return audit, ctx.Err()
}

func (e *Engine) SessionID() string {
	e.stateMu.RLock()
	defer e.stateMu.RUnlock()
	return e.sessionID
}

func (e *Engine) Mode() permission.Mode {
	e.stateMu.RLock()
	defer e.stateMu.RUnlock()
	return e.cfg.Mode
}

func (e *Engine) ModelName() string {
	e.stateMu.RLock()
	defer e.stateMu.RUnlock()
	return e.cfg.Selection.Model
}

// Effort 线程安全返回当前会话的思考强度档位，空值回落为 "off"。
func (e *Engine) Effort() string {
	e.stateMu.RLock()
	defer e.stateMu.RUnlock()
	if e.cfg.Effort == "" {
		return "off"
	}
	return e.cfg.Effort
}

func (e *Engine) Config() config.RuntimeConfig {
	e.stateMu.RLock()
	defer e.stateMu.RUnlock()
	return cloneRuntime(e.cfg)
}

func cloneRuntime(cfg config.RuntimeConfig) config.RuntimeConfig {
	cfg.Agent.InteractiveExtra = slices.Clone(cfg.Agent.InteractiveExtra)
	cfg.Sources = slices.Clone(cfg.Sources)
	cfg.Warnings = slices.Clone(cfg.Warnings)
	cfg.ProviderAliases = slices.Clone(cfg.ProviderAliases)
	cfg.ProviderChoices = cloneProviderChoices(cfg.ProviderChoices)
	cfg.Rules.AllowCommands = slices.Clone(cfg.Rules.AllowCommands)
	cfg.Rules.DenyCommands = slices.Clone(cfg.Rules.DenyCommands)
	cfg.Rules.ProtectPaths = slices.Clone(cfg.Rules.ProtectPaths)
	cfg.Rules.GrantScopeTools = slices.Clone(cfg.Rules.GrantScopeTools)
	cfg.MCP.Allow = slices.Clone(cfg.MCP.Allow)
	cfg.MCP.Servers = maps.Clone(cfg.MCP.Servers)
	for name, server := range cfg.MCP.Servers {
		server.Args = slices.Clone(server.Args)
		server.Env = maps.Clone(server.Env)
		server.EnvVars = maps.Clone(server.EnvVars)
		cfg.MCP.Servers[name] = server
	}
	return cfg
}

func cloneProviderChoices(src []config.ProviderChoice) []config.ProviderChoice {
	if src == nil {
		return nil
	}
	dst := slices.Clone(src)
	for i := range dst {
		dst[i].Models = slices.Clone(dst[i].Models)
	}
	return dst
}

func (e *Engine) Usage() llm.Usage {
	e.stateMu.RLock()
	defer e.stateMu.RUnlock()
	return e.usage
}

func (e *Engine) MCPStatus() []string {
	e.stateMu.RLock()
	defer e.stateMu.RUnlock()
	var status []string
	for _, name := range slices.Sorted(maps.Keys(e.cfg.MCP.Servers)) {
		status = append(status, name+": unavailable")
	}
	return status
}

func (e *Engine) ListSessions() ([]sessions.Info, error) {
	e.stateMu.RLock()
	base := e.cfg.Base
	e.stateMu.RUnlock()
	return e.rec.List(base)
}
