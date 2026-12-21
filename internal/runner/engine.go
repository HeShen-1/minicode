package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

// Engine owns conversation state for a single session.
type Engine struct {
	cfg             config.RuntimeConfig
	model           llm.LanguageModel
	rec             *sessions.Recorder
	mu              sync.Mutex   // 序列化回合和会话变更。
	stateMu         sync.RWMutex // 让宿主回调可读取状态。
	reads           *tools.ReadTracker
	usage           llm.Usage
	sessionID       string
	resumed         bool
	resumeWarnings  []string
	manualAttempts  int
	messages        []llm.Message
	userTurn        int
	gate            *permission.Gate
	ceiling         *permission.Gate
	mcp             *mcp.Manager
	mcpDiscovered   bool
	subagentModels  map[subagentProviderKey]llm.LanguageModel
	checkpoints     []*turnCheckpoint
	checkpointBytes int64
	checkpointCount int
	undoApplyHook   func(rel string, entry *fileSnapshot) error // 仅用于包内单测确定性注入阶段二中途失败。
	undoTmpHook     func(dir *os.Root, tmp string)              // 仅用于包内单测确定性模拟外部调包临时文件。
}

func New(cfg config.RuntimeConfig, model llm.LanguageModel, recorder *sessions.Recorder) *Engine {
	if recorder == nil {
		recorder = sessions.New(sessions.Dir())
	}
	cloned := cloneRuntime(cfg)
	var mcpMgr *mcp.Manager
	if len(cloned.MCP.Servers) > 0 {
		mcpMgr = mcp.NewManager(cloned.MCP)
	}
	return &Engine{cfg: cloned, model: model, rec: recorder, reads: tools.NewReadTracker(), mcp: mcpMgr}
}

var _ Runner = (*Engine)(nil)

var errTurnBudget = errors.New("model turn budget exhausted")

type turn struct {
	engine             *Engine
	ctx                context.Context
	result             *TurnResult
	emit               EventFunc
	prompt             PromptFunc
	instructionSources []string
	mu                 sync.Mutex
	promptMu           sync.Mutex
	writeMu            sync.Mutex
	position           sessions.AuditPosition
	attemptSeq         int // 本模型轮内所有物理请求（主/重试/压缩/子代理）单调递增序号，不污染父 position.Attempt
	block              strings.Builder
	thinkingStart      time.Time
	thinking           strings.Builder
	continuation       bool
	mainCalled         bool
	compacting         bool
	denied             string
	modelErr           error
	captureErr         error
	permissions        map[string]permission.PermissionAudit
	toolDetails        map[toolInvocation]toolDetails
	toolLifecycle      map[toolInvocation]*toolProgressGate
	toolUICallIDs      map[toolInvocation]string
	usedUICallIDs      map[string]struct{}
	uiCallSeq          int
	checkpoint         *turnCheckpoint
	writePolicy        *tools.WriteTargetPolicy
}

func (e *Engine) RunTurn(parent context.Context, req TurnRequest, prompt PromptFunc, emit EventFunc) (result TurnResult) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	e.mu.Lock()
	defer e.mu.Unlock()
	t := &turn{engine: e, ctx: ctx, result: &result, emit: emit, prompt: prompt, permissions: make(map[string]permission.PermissionAudit), toolDetails: make(map[toolInvocation]toolDetails), toolLifecycle: make(map[toolInvocation]*toolProgressGate), toolUICallIDs: make(map[toolInvocation]string), usedUICallIDs: make(map[string]struct{})}
	if req.WritePolicy != nil {
		t.writePolicy = &tools.WriteTargetPolicy{
			RelPath:       req.WritePolicy.RelPath,
			ForbidExist:   req.WritePolicy.ForbidExist,
			ForbidSymlink: req.WritePolicy.ForbidSymlink,
		}
	}
	result.SessionID = req.SessionID
	defer func() {
		kind := EventTurnFinished
		switch result.Outcome {
		case TurnInterrupted:
			kind = EventTurnInterrupted
		case TurnOK:
		default:
			kind = EventTurnFailed
		}
		final := result
		t.publish(Event{Kind: kind, Result: &final})
	}()
	if ctx.Err() != nil {
		t.setOutcome(ctx, agent.RunResult{})
		return result
	}
	if strings.TrimSpace(req.Prompt) == "" && len(req.Attachments) == 0 {
		result.Outcome, result.Err = TurnFailed, errors.New("empty user input")
		return result
	}
	// /init 等携带禁符号链接策略的回合，必须在 SystemPromptContext 加载指令前先核对目标路径，
	// 防止工作区内符号链接 AGENTS.md -> secret.txt 被悄悄读入首轮系统提示词。
	if t.writePolicy != nil && t.writePolicy.ForbidSymlink {
		root, openErr := os.OpenRoot(e.cfg.Base)
		if openErr != nil {
			result.Outcome, result.Err = TurnFailed, fmt.Errorf("open workspace: %w", openErr)
			return result
		}
		info, statErr := root.Lstat(t.writePolicy.RelPath)
		_ = root.Close()
		if statErr == nil && !info.Mode().IsRegular() {
			result.Outcome, result.Err = TurnFailed, fmt.Errorf("%s is not a regular file (symlink or directory); refusing to proceed", t.writePolicy.RelPath)
			return result
		}
		if statErr != nil && !os.IsNotExist(statErr) {
			result.Outcome, result.Err = TurnFailed, fmt.Errorf("inspect %s: %w", t.writePolicy.RelPath, statErr)
			return result
		}
	}
	system, sources, err := e.cfg.SystemPromptContext(ctx, prompt != nil)
	if err != nil {
		result.Outcome, result.Err = TurnFailed, err
		return result
	}
	if ctx.Err() != nil {
		t.setOutcome(ctx, agent.RunResult{})
		return result
	}
	if err := e.ensureMCPDiscovered(ctx); err != nil {
		t.setOutcome(ctx, agent.RunResult{})
		return result
	}
	e.userTurn++
	t.checkpoint = newTurnCheckpoint(e.userTurn)
	defer func() { e.pushCheckpoint(t.checkpoint) }()
	e.manualAttempts = 0
	if e.resumed {
		system += "\n" + sessions.StaleHintText
		sources = append(sources, "session resume")
	}
	t.instructionSources = sources
	e.rec.OpenAudited(sessions.Meta{Cwd: e.cfg.Base, StartedAt: time.Now(), Profile: "default", Model: e.cfg.Selection.Model})
	if path := e.rec.Path(); path != "" {
		result.SessionID = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	}
	e.stateMu.Lock()
	previousID := e.sessionID
	e.sessionID = result.SessionID
	e.stateMu.Unlock()
	if result.SessionID != previousID {
		for _, gate := range []*permission.Gate{e.gate, e.ceiling} {
			if gate != nil {
				gate.ResetSessionGrants(result.SessionID)
			}
		}
	}
	for _, warning := range e.resumeWarnings {
		t.publish(Event{Kind: EventStatus, Status: warning})
	}
	e.resumeWarnings = nil
	t.position = sessions.AuditPosition{SessionID: result.SessionID, UserTurn: e.userTurn}
	e.setupGates(t)
	t.publish(Event{Kind: EventStatus, Status: "running"})
	promptText := req.Prompt
	if !req.SkipReferences {
		promptText = expandReferences(e.cfg.Base, req.Prompt)
	}
	message := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: promptText}}}
	for _, image := range req.Attachments {
		message.Blocks = append(message.Blocks, llm.Block{Type: llm.BlockImage, Image: &image})
	}
	e.messages = append(e.messages, message)
	e.rec.Message(message)

	spec := e.cfg.Agent
	commandOpts := []tools.CommandOption{tools.WithInteractiveExtra(spec.InteractiveExtra)}
	if spec.CommandTimeoutMS > 0 {
		commandOpts = append(commandOpts, tools.WithCommandTimeout(time.Duration(spec.CommandTimeoutMS)*time.Millisecond))
	}
	command := tools.NewCommandRunner(commandOpts...)
	defer command.Background().KillAll()
	registry := t.registry(command)
	opts := map[string]any{}
	if e.cfg.Selection.Protocol == "anthropic" {
		opts["prompt_cache"] = spec.PromptCache
	}
	if spec.MaxTokens > 0 {
		opts["max_tokens"] = spec.MaxTokens
	}
	for k, v := range config.EffortOptsForProtocol(e.cfg.Selection.Protocol, e.Effort()) {
		if k == "prompt_cache" || k == "max_tokens" {
			continue
		}
		opts[k] = v
	}
	ag := agent.Agent{Model: turnModel{t}, System: system, Tools: registry,
		Out: io.Discard, Events: t, Opts: opts, LoopDetection: spec.LoopDetection, ParallelTools: spec.ParallelTools}
	if spec.TurnCompaction {
		compactor := newCompactor(t)
		compactor.beforeTurn(ctx, ag.Model, &e.messages, system, registry)
		ag.TurnCompactor = compactor
	}
	run := ag.RunStream(ctx, &e.messages, t)
	t.setOutcome(ctx, run)
	if result.Outcome == TurnOK {
		t.flushThinking()
	} else {
		t.resetThinking()
	}
	t.flushText()
	if t.captureErr != nil {
		t.publish(Event{Kind: EventStatus, Status: "private capture failed: " + t.captureErr.Error()})
	}
	return result
}

func (t *turn) setDenied(reason string) {
	if reason == "" {
		return
	}
	t.mu.Lock()
	if t.denied == "" {
		t.denied = reason
	}
	t.mu.Unlock()
}

func (t *turn) deniedReason() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.denied
}

func (t *turn) setOutcome(ctx context.Context, run agent.RunResult) {
	result := t.result
	denied := t.deniedReason()
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		result.Outcome, result.Err = TurnBudgetExceeded, ctx.Err()
	case ctx.Err() != nil || run.Interrupted:
		result.Outcome, result.Err = TurnInterrupted, context.Canceled
	case denied != "":
		result.Outcome, result.Err = TurnPermissionDenied, errors.New(denied)
	case errors.Is(t.modelErr, errTurnBudget) || run.TurnLimit || run.LoopDetected || run.Truncated:
		result.Outcome, result.Err = TurnBudgetExceeded, errors.New("model turn or output budget exhausted")
	case run.Failed:
		result.Outcome, result.Err = TurnFailed, t.modelErr
		if result.Err == nil {
			result.Err = errors.New(run.Answer)
		}
	default:
		result.Outcome, result.Answer = TurnOK, run.Answer
	}
}

func (t *turn) publish(event Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.send(event)
}

func (t *turn) send(event Event) {
	if t.emit != nil {
		t.emit(event)
	}
}

func (t *turn) blockID() string {
	return fmt.Sprintf("%d/%d/%d", t.position.UserTurn, t.position.ModelTurn, t.position.Attempt)
}

func (t *turn) TextDelta(text string) {
	t.mu.Lock()
	t.flushThinkingLocked()
	t.block.WriteString(text)
	t.send(Event{Kind: EventTextDelta, BlockID: t.blockID(), Text: text})
	t.mu.Unlock()
}

func (t *turn) ThinkingDelta(text string) {
	if text == "" {
		return
	}
	if t.ctx != nil && t.ctx.Err() != nil {
		return
	}
	t.mu.Lock()
	if t.thinkingStart.IsZero() {
		t.thinkingStart = time.Now()
	}
	t.thinking.WriteString(text)
	t.send(Event{Kind: EventThinkingDelta, BlockID: t.blockID(), Text: text})
	t.mu.Unlock()
}

func (t *turn) flushThinking() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flushThinkingLocked()
}

func (t *turn) flushThinkingLocked() {
	if t.thinking.Len() == 0 {
		return
	}
	if (t.ctx != nil && t.ctx.Err() != nil) || t.modelErr != nil || t.denied != "" ||
		(t.result != nil && t.result.Outcome != "" && t.result.Outcome != TurnOK) {
		t.thinking.Reset()
		t.thinkingStart = time.Time{}
		return
	}
	var dur int64
	if !t.thinkingStart.IsZero() {
		dur = max(0, time.Since(t.thinkingStart).Milliseconds())
	}
	t.send(Event{
		Kind:       EventThinkingFinalized,
		BlockID:    t.blockID(),
		Text:       t.thinking.String(),
		DurationMS: dur,
	})
	t.thinking.Reset()
	t.thinkingStart = time.Time{}
}

func (t *turn) resetThinking() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.thinking.Reset()
	t.thinkingStart = time.Time{}
}

func (t *turn) flushText() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.block.Len() != 0 {
		t.send(Event{Kind: EventTextFinalized, BlockID: t.blockID(), Text: t.block.String()})
		t.block.Reset()
	}
}

func (t *turn) TurnStart(modelTurn int) {
	t.mu.Lock()
	changed := t.position.ModelTurn != modelTurn
	if changed {
		t.position.ModelTurn, t.position.Attempt, t.attemptSeq = modelTurn, 0, 0
		// 轮次推进时清空已结束的 uintptr 轮内索引，避免 GC 复用地址串台（保留 usedUICallIDs 与 uiCallSeq 保证全回合唯一）。
		clear(t.toolLifecycle)
		clear(t.toolUICallIDs)
	}
	t.mu.Unlock()
	if changed {
		t.resetThinking()
	}
	t.mainCalled = false
	t.engine.rec.TurnStart(modelTurn)
}
func (t *turn) Message(m llm.Message) {
	t.flushThinking()
	t.flushText()
	t.engine.rec.Message(m)
}
func (t *turn) TurnEnd(modelTurn int, usage llm.Usage) { t.engine.rec.TurnEnd(modelTurn, usage) }
