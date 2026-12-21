package runner

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"net/http/httptrace"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/task"
	"github.com/HeShen-1/minicode/internal/textcut"
	"github.com/HeShen-1/minicode/internal/tools"
)

// subagentProviderKey 缓存具名 provider 实例的指纹键：只要配置、端点或重试策略变化就自动失效。
type subagentProviderKey struct {
	name      string
	protocol  string
	model     string
	baseURL   string
	apiKeyEnv string
	retries   int
}

// taskSummarySlot 绑定单次 task 调用上下文，避免供应商返回空或重复 CallID 时串改摘要，
// 同时携带 invocation 身份用于严格保序 EventToolStart -> EventToolProgress* -> EventToolFinish。
type taskSummarySlot struct {
	inv     toolInvocation
	mu      sync.Mutex
	summary task.RunSummary
	ok      bool
}

type taskSummarySlotKey struct{}

func withTaskSummarySlot(ctx context.Context, slot *taskSummarySlot) context.Context {
	return context.WithValue(ctx, taskSummarySlotKey{}, slot)
}

func taskSummarySlotFromContext(ctx context.Context) *taskSummarySlot {
	if ctx == nil {
		return nil
	}
	slot, _ := ctx.Value(taskSummarySlotKey{}).(*taskSummarySlot)
	return slot
}

func (s *taskSummarySlot) set(summary task.RunSummary) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.summary = summary
	s.ok = true
	s.mu.Unlock()
}

func (s *taskSummarySlot) take() (task.RunSummary, bool) {
	if s == nil {
		return task.RunSummary{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.summary, s.ok
}

// toolProgressGate 守卫并发工具批次的事件时序：缓冲抢跑在 EventToolStart 之前的进度，
// 并在 EventToolFinish 之后丢弃迟到进度。
type toolProgressGate struct {
	started  bool
	finished bool
	pending  []Event
}

func (t *turn) progressGateLocked(key toolInvocation) *toolProgressGate {
	if t.toolLifecycle == nil {
		t.toolLifecycle = make(map[toolInvocation]*toolProgressGate)
	}
	g := t.toolLifecycle[key]
	if g == nil {
		g = &toolProgressGate{}
		t.toolLifecycle[key] = g
	}
	return g
}

func (t *turn) markToolStartedLocked(key toolInvocation) {
	g := t.progressGateLocked(key)
	g.started = true
	if !g.finished && len(g.pending) > 0 {
		for _, ev := range g.pending {
			t.send(ev)
		}
	}
	g.pending = nil
}

func (t *turn) markToolFinishedLocked(key toolInvocation) {
	if g := t.toolLifecycle[key]; g != nil {
		g.finished = true
		g.pending = nil
		// 立即移除 uintptr 键，避免后续 GC/压缩复用同一 map 地址时命中旧终态门；
		// 既有调用通过持有的 *toolProgressGate 指针仍能感知 finished=true 并丢弃迟到进度。
		delete(t.toolLifecycle, key)
	}
}

func (t *turn) publishToolProgress(gate *toolProgressGate, ev Event) {
	if gate == nil {
		t.publish(ev)
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if gate.finished {
		return
	}
	if !gate.started {
		gate.pending = append(gate.pending, ev)
		return
	}
	t.send(ev)
}

// uiCallIDForLocked 为每个工具调用实例分配本回合内唯一的 UI 事件 CallID，
// 防止供应商返回空串或重复 CallID 导致主屏 activeTools 行互相覆盖，同时不改变审计落盘的原始 CallID。
func (t *turn) uiCallIDForLocked(key toolInvocation, rawID string) string {
	if t.toolUICallIDs == nil {
		t.toolUICallIDs = make(map[toolInvocation]string)
	}
	if existing, ok := t.toolUICallIDs[key]; ok {
		return existing
	}
	if t.usedUICallIDs == nil {
		t.usedUICallIDs = make(map[string]struct{})
	}
	uiID := rawID
	if uiID == "" {
		t.uiCallSeq++
		uiID = fmt.Sprintf("%s#%d", key.name, t.uiCallSeq)
	} else if _, taken := t.usedUICallIDs[uiID]; taken {
		t.uiCallSeq++
		uiID = fmt.Sprintf("%s#%d", uiID, t.uiCallSeq)
	}
	for _, taken := t.usedUICallIDs[uiID]; taken; _, taken = t.usedUICallIDs[uiID] {
		t.uiCallSeq++
		uiID = fmt.Sprintf("%s#%d", key.name, t.uiCallSeq)
	}
	t.toolUICallIDs[key] = uiID
	t.usedUICallIDs[uiID] = struct{}{}
	return uiID
}

func (t *turn) bindTaskProgress(key toolInvocation, rawID string) (string, *toolProgressGate) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.uiCallIDForLocked(key, rawID), t.progressGateLocked(key)
}

// childCommandProcessHook 在子代理命令通过全部权限与 TTY 校验并真正 cmd.Start 成功后触发，
// 避免交互命令预检拒绝误标 had_commands，也避免空 CallID/中途取消命令漏标。
type childCommandProcessHook struct {
	onStart func()
}

func (childCommandProcessHook) Started(int, string)            {}
func (childCommandProcessHook) Chunk(int, string)              {}
func (childCommandProcessHook) TimeoutSoon(int, time.Duration) {}
func (childCommandProcessHook) Backgrounded(int, int)          {}
func (childCommandProcessHook) Finished(int, int, int)         {}
func (h childCommandProcessHook) ProcessStarted(int)           { h.onStart() }
func (childCommandProcessHook) ForegroundEnded(int)            {}

func (e *Engine) cachedSubagentProvider(name string, sel config.Selection, retries int) (llm.LanguageModel, error) {
	key := subagentProviderKey{
		name:      name,
		protocol:  sel.Protocol,
		model:     sel.Model,
		baseURL:   sel.BaseURL,
		apiKeyEnv: sel.APIKeyEnv,
		retries:   retries,
	}
	e.stateMu.RLock()
	cached := e.subagentModels[key]
	e.stateMu.RUnlock()
	if cached != nil {
		return cached, nil
	}
	m, err := llm.NewProvider(sel.Protocol, sel.Model, sel.BaseURL, sel.APIKeyEnv, llm.WithRetries(retries))
	if err != nil {
		return nil, err
	}
	e.stateMu.Lock()
	if e.subagentModels == nil {
		e.subagentModels = make(map[subagentProviderKey]llm.LanguageModel)
	}
	if existing := e.subagentModels[key]; existing != nil {
		e.stateMu.Unlock()
		return existing, nil
	}
	e.subagentModels[key] = m
	e.stateMu.Unlock()
	return m, nil
}

func (t *turn) taskTool() tools.Tool {
	e := t.engine
	var childOpts map[string]any
	if e.cfg.Agent.MaxTokens > 0 {
		childOpts = map[string]any{"max_tokens": e.cfg.Agent.MaxTokens}
	}
	return task.NewTool(task.Deps{
		ParentGate:         e.gate,
		Base:               e.cfg.Base,
		Mode:               e.cfg.Mode,
		Rules:              e.cfg.Rules,
		SessionsRoot:       "", // 单一事件流真相：不创建独立子会话 JSONL 文件
		ResolveModel:       t.resolveSubagentModel,
		ToolsetWithCleanup: t.childToolset,
		ProgressFactory:    t.newTaskProgress,
		AuditPermission:    func(a permission.PermissionAudit) { t.recordChildPermission("", a) },
		OnResult:           t.recordTaskSummary,
		Opts:               childOpts,
		APIRetries:         e.cfg.Agent.APIRetries,
	})
}

func (t *turn) recordChildPermission(subagentCallID string, a permission.PermissionAudit) {
	// 非交互（-p）下，子代理触发权限拒绝不得被子模型文本回复悄悄吞掉，必须置父回合为 TurnPermissionDenied。
	if a.Decision == permission.Deny && t.prompt == nil {
		callRef := subagentCallID
		if callRef == "" {
			callRef = a.CallID
		}
		t.setDenied(fmt.Sprintf("permission denied for subagent %s (%s)", a.Tool, callRef))
	}
	t.engine.rec.PermissionDecision(sessions.PermissionDecision{
		SubagentCallID: subagentCallID,
		Tool:           a.Tool,
		Action:         string(a.Action),
		Mode:           string(a.Mode),
		Decision:       string(a.Decision),
		Asked:          a.Asked,
		Answer:         a.Answer,
		Reason:         a.Reason,
		Detail:         a.Detail,
	})
}

// recordChildWriteSnapshot 记录子代理写快照至父回合 /undo 检查点，同时撤销父会话活 ReadTracker
// 并追加 read_invalidated 落盘事件，避免主会话或 --resume 复用子代理改写前的旧读授权。
func (t *turn) recordChildWriteSnapshot(snap tools.WriteSnapshot) {
	t.recordWriteSnapshot(snap)
	base := snap.Base
	if base == "" {
		base = t.engine.cfg.Base
	}
	localRel := filepath.Clean(snap.RelPath)
	if localRel != "" && localRel != "." && filepath.IsLocal(localRel) {
		if abs, err := tools.ResolveIn(base, localRel); err == nil && abs != "" {
			t.engine.reads.Forget(abs)
		} else {
			t.engine.reads.Forget(filepath.Join(base, localRel))
		}
		t.engine.rec.ReadInvalidated(filepath.ToSlash(localRel))
	}
}

// childToolset 为单次子代理调用构造隔离的工具集：独立读追踪、独立后台命令表及确定性清理，
// 同步继承主门/CommandCeiling 约束、串行工作区写锁与本轮 /undo 检查点写/命令追踪。
func (t *turn) childToolset(parentCtx context.Context, childGate *permission.Gate) ([]tools.Tool, func()) {
	e := t.engine
	base := e.cfg.Base
	spec := e.cfg.Agent
	subagentCallID := permission.CallID(parentCtx)

	childReads := tools.NewReadTracker()
	commandOpts := []tools.CommandOption{
		tools.WithInteractiveExtra(spec.InteractiveExtra),
		tools.WithCommandHooks(childCommandProcessHook{onStart: func() {
			t.mu.Lock()
			t.markCheckpointCommandLocked()
			t.mu.Unlock()
		}}),
	}
	if spec.CommandTimeoutMS > 0 {
		commandOpts = append(commandOpts, tools.WithCommandTimeout(time.Duration(spec.CommandTimeoutMS)*time.Millisecond))
	}
	childCmd := tools.NewCommandRunner(commandOpts...)

	auditChild := func(a permission.PermissionAudit) {
		t.recordChildPermission(subagentCallID, a)
	}
	childGate.SetAudit(auditChild)

	cmdTool := childCmd.NewTool(base, childGate)
	if e.ceiling != nil && e.cfg.Mode != e.cfg.CommandCeiling {
		childCeiling := permission.NewGate(e.cfg.CommandCeiling, e.cfg.Rules, nil, nil)
		childCeiling.FollowParent(e.ceiling)
		childCeiling.SetAudit(auditChild)
		restricted := childCmd.NewTool(base, childCeiling)
		cmdTool.Run = func(ctx context.Context, args map[string]any) (string, bool) {
			// 不受信任的 plan 覆盖须同时满足 plan 只读政策和原档位授权。
			input, _ := args["command"].(string)
			req := permission.Request{Tool: cmdTool.Name, Action: permission.ActionExecute, Command: input}
			if d, reason, _ := childGate.CheckV2(ctx, req); d != permission.Allow {
				return reason, true
			}
			return restricted.Run(ctx, args)
		}
	}

	writeTool := tools.NewWriteFile(base, childGate)
	writeRun := writeTool.Run
	writeTool.Run = func(ctx context.Context, args map[string]any) (string, bool) {
		// 串行化并发子代理的工作区写入，避免同路径竞态丢改写或破坏 /undo 快照连续性。
		t.writeMu.Lock()
		defer t.writeMu.Unlock()
		ctx = tools.WithWriteObserver(ctx, t.recordChildWriteSnapshot)
		ctx = tools.WithWriteTargetPolicy(ctx, t.writePolicy)
		return writeRun(ctx, args)
	}

	editTool := tools.NewEditFile(base, childGate, childReads)
	editRun := editTool.Run
	editTool.Run = func(ctx context.Context, args map[string]any) (string, bool) {
		t.writeMu.Lock()
		defer t.writeMu.Unlock()
		ctx = tools.WithWriteObserver(ctx, t.recordChildWriteSnapshot)
		ctx = tools.WithWriteTargetPolicy(ctx, t.writePolicy)
		return editRun(ctx, args)
	}

	readTool := tools.NewReadFileTracked(base, childGate, childReads)
	readRun := readTool.Run
	readTool.Run = func(ctx context.Context, args map[string]any) (string, bool) {
		return readRun(tools.WithWriteTargetPolicy(ctx, t.writePolicy), args)
	}
	if readRich := readTool.RunRich; readRich != nil {
		readTool.RunRich = func(ctx context.Context, args map[string]any) ([]llm.Block, bool) {
			return readRich(tools.WithWriteTargetPolicy(ctx, t.writePolicy), args)
		}
	}

	list := []tools.Tool{
		readTool,
		writeTool,
		editTool,
		tools.NewGlob(base, childGate),
		tools.NewGrep(base, childGate),
		cmdTool,
		childCmd.NewOutputTool(),
		childCmd.NewListTool(),
	}
	if e.cfg.WebFetch.Enabled {
		list = append(list, tools.NewWebFetch(childGate, e.cfg.WebFetch))
	}
	return list, childCmd.Background().KillAll
}

func (t *turn) resolveSubagentModel(_ context.Context, req task.ModelRequest) (llm.LanguageModel, string, error) {
	e := t.engine
	name := strings.TrimSpace(req.Name)
	if name == "" || name == "default" {
		e.stateMu.RLock()
		inner := e.model
		sel := e.cfg.Selection
		sources := slices.Clone(e.cfg.Sources)
		e.stateMu.RUnlock()
		if inner == nil {
			return nil, "", errors.New("主模型未配置")
		}
		return subagentModel{t: t, inner: inner, sel: sel, callID: req.CallID, sources: sources}, sel.Model, nil
	}
	// 具名 provider 严格走 LoadRuntime：执行全局优先、未信任项目禁配 [provider.*] 与端点校验。
	rt, err := config.LoadRuntime(e.cfg.Base, config.RuntimeOverrides{Provider: name})
	if err != nil {
		return nil, "", err
	}
	inner, err := e.cachedSubagentProvider(name, rt.Selection, e.cfg.Agent.APIRetries)
	if err != nil {
		return nil, "", err
	}
	return subagentModel{t: t, inner: inner, sel: rt.Selection, callID: req.CallID, sources: rt.Sources}, rt.Selection.Model, nil
}

type subagentModel struct {
	t       *turn
	inner   llm.LanguageModel
	sel     config.Selection
	callID  string
	sources []string
}

func (m subagentModel) effectiveOpts(opts map[string]any) map[string]any {
	spec := m.t.engine.cfg.Agent
	needMaxTokens := spec.MaxTokens > 0
	needPromptCache := m.sel.Protocol == "anthropic"
	if !needMaxTokens && !needPromptCache {
		return opts
	}
	out := maps.Clone(opts)
	if out == nil {
		out = make(map[string]any, 2)
	}
	// 子代理内层压缩调用（history.Compact）传入 opts=nil，必须在请求边界兜底补齐 max_tokens 与协议适配的 prompt_cache。
	if needMaxTokens {
		if _, ok := out["max_tokens"]; !ok {
			out["max_tokens"] = spec.MaxTokens
		}
	}
	if needPromptCache {
		if _, ok := out["prompt_cache"]; !ok {
			out["prompt_cache"] = spec.PromptCache
		}
	}
	return out
}

func (m subagentModel) begin(ctx context.Context, system string, schemas []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (context.Context, llm.LanguageModel, map[string]any) {
	t := m.t
	effective := m.effectiveOpts(opts)
	kind := sessions.UsageSubagent
	instructionSources := []string{"subagent"}
	switch llm.CallKindFromContext(ctx) {
	case string(sessions.UsageCompact):
		kind = sessions.UsageCompact
		instructionSources = []string{"built-in compaction prompt"}
	case string(sessions.UsageRetry):
		kind = sessions.UsageRetry
	case string(sessions.UsageContinuation):
		kind = sessions.UsageContinuation
	default:
		if system == config.CompactPrompt && len(schemas) == 0 {
			kind = sessions.UsageCompact
			instructionSources = []string{"built-in compaction prompt"}
		}
	}
	pos := t.nextSubagentAttempt()
	preview := t.buildRequestAuditPreview(pos, kind, m.callID, m.sel, m.sources, instructionSources, system, schemas, msgs)
	var captured atomic.Pointer[llm.RequestCapture]
	var sent atomic.Bool
	if t.engine.rec.Path() != "" {
		ctx = llm.WithRequestObserver(ctx, func(c llm.RequestCapture) { captured.Store(&c) })
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) { sent.Store(info.Err == nil) },
		})
	}
	ctx = llm.WithRetryNotify(ctx, func(n llm.RetryNotice) {
		preview.AuditPosition = t.nextSubagentAttempt()
		captured.Store(nil)
		sent.Store(false)
		t.publish(Event{Kind: EventStatus, Status: n.String()})
	})
	ctx = llm.WithUsageObserver(ctx, func(record llm.UsageRecord) {
		row := preview
		if record.CallKind != "" {
			row.CallKind = sessions.UsageCallKind(record.CallKind)
		}
		row.EffectiveOptions = maps.Clone(preview.EffectiveOptions)
		if capture := captured.Load(); capture != nil {
			t.recordWireRequest(&row, *capture, sent.Load())
		} else {
			maps.Copy(row.EffectiveOptions, effective)
		}
		t.engine.rec.RequestAudit(row)
		t.addUsage(row.AuditPosition, row.Model, m.callID, record)
	})
	return ctx, llm.Accounted(m.inner, string(kind)), effective
}

func (m subagentModel) Generate(ctx context.Context, system string, schemas []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (llm.Result, error) {
	ctx, model, effective := m.begin(ctx, system, schemas, msgs, opts)
	return model.Generate(ctx, system, schemas, msgs, effective)
}

func (m subagentModel) GenerateStream(ctx context.Context, system string, schemas []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (iter.Seq[llm.StreamEvent], error) {
	ctx, model, effective := m.begin(ctx, system, schemas, msgs, opts)
	return model.GenerateStream(ctx, system, schemas, msgs, effective)
}

func (t *turn) newTaskProgress(ctx context.Context, callID string) task.Progress {
	p := &taskProgress{t: t, callID: callID}
	if slot := taskSummarySlotFromContext(ctx); slot != nil {
		p.callID, p.gate = t.bindTaskProgress(slot.inv, callID)
	}
	return p
}

type taskProgress struct {
	t       *turn
	callID  string
	gate    *toolProgressGate
	mu      sync.Mutex
	prompt  string
	turnNum int
}

func (p *taskProgress) Started(_ int, prompt string) {
	p.mu.Lock()
	p.prompt = taskSnippet(prompt, 80)
	p.mu.Unlock()
}

func (p *taskProgress) Turn(_ int, turn int) {
	p.mu.Lock()
	p.turnNum = turn
	snippet := p.prompt
	p.mu.Unlock()
	text := fmt.Sprintf("turn %d", turn)
	if snippet != "" {
		text += " · " + snippet
	}
	p.t.publishToolProgress(p.gate, Event{
		Kind: EventToolProgress,
		Tool: &ToolEvent{CallID: p.callID, Name: "task", Text: text},
	})
}

func (p *taskProgress) Tool(_ int, name string, input map[string]any) {
	p.mu.Lock()
	turnNum := p.turnNum
	p.mu.Unlock()
	label := taskToolLabel(name)
	target := taskSnippet(toolTarget(name, input), 60)
	var b strings.Builder
	if turnNum > 0 {
		fmt.Fprintf(&b, "turn %d · ", turnNum)
	}
	b.WriteString(label)
	if target != "" {
		b.WriteByte(' ')
		b.WriteString(target)
	}
	p.t.publishToolProgress(p.gate, Event{
		Kind: EventToolProgress,
		Tool: &ToolEvent{CallID: p.callID, Name: "task", Text: b.String()},
	})
}

func (p *taskProgress) Done(int, string, bool, bool) {}
func (p *taskProgress) Cancelled(int)                {}

func (t *turn) recordTaskSummary(ctx context.Context, summary task.RunSummary) {
	if slot := taskSummarySlotFromContext(ctx); slot != nil {
		slot.set(summary)
	}
}

func taskToolLabel(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "read_file", "read":
		return "Read"
	case "edit_file", "edit":
		return "Edit"
	case "write_file", "write":
		return "Write"
	case "run_command", "bash", "shell":
		return "Bash"
	case "glob":
		return "Glob"
	case "grep":
		return "Grep"
	case "web_fetch":
		return "Fetch"
	case "task_output", "command_output":
		return "Output"
	case "list_background_tasks", "command_list":
		return "Jobs"
	default:
		if clean := taskSnippet(name, 32); clean != "" {
			return clean
		}
		return "Tool"
	}
}

// formatTaskSummary 生成紧凑的单行子代理终态摘要，保证主屏定稿呈现为单行 ● Task ...。
func formatTaskSummary(summary task.RunSummary, out string, failed bool) string {
	parts := make([]string, 0, 7)
	if summary.Turns == 1 {
		parts = append(parts, "1 turn")
	} else if summary.Turns > 1 {
		parts = append(parts, fmt.Sprintf("%d turns", summary.Turns))
	}
	if summary.ToolCalls == 1 {
		parts = append(parts, "1 tool")
	} else if summary.ToolCalls > 1 {
		parts = append(parts, fmt.Sprintf("%d tools", summary.ToolCalls))
	}
	parts = append(parts, formatTaskDuration(summary.DurationMS))
	if totalTok := summary.Usage.Input + summary.Usage.Output; totalTok > 0 {
		parts = append(parts, formatTaskTokens(totalTok))
	}
	if snippet := taskSnippet(summary.Prompt, 60); snippet != "" {
		parts = append(parts, snippet)
	}
	if summary.TurnLimit {
		parts = append(parts, "[turn limit]")
	}
	if summary.LoopDetected {
		parts = append(parts, "[loop detected]")
	}
	if summary.Truncated {
		parts = append(parts, "[truncated]")
	}
	if summary.Interrupted {
		parts = append(parts, "interrupted")
	} else if summary.Failed || failed {
		if reason := taskFailureReason(out); reason != "" {
			parts = append(parts, "failed: "+reason)
		} else {
			parts = append(parts, "failed")
		}
	}
	return strings.Join(parts, " · ")
}

func formatTaskDuration(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	d := time.Duration(ms) * time.Millisecond
	if d < 60*time.Second {
		tenths := (d + 50*time.Millisecond) / (100 * time.Millisecond)
		if tenths < 600 {
			return fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
		}
		d = 60 * time.Second
	}
	totalSecs := int(d.Round(time.Second) / time.Second)
	hours := totalSecs / 3600
	mins := (totalSecs % 3600) / 60
	secs := totalSecs % 60
	if hours > 0 {
		return fmt.Sprintf("%dh%02dm%02ds", hours, mins, secs)
	}
	return fmt.Sprintf("%dm%02ds", mins, secs)
}

func formatTaskTokens(total int) string {
	switch {
	case total >= 1_000_000:
		return fmt.Sprintf("%.1fM tok", float64(total)/1_000_000.0)
	case total >= 1000:
		return fmt.Sprintf("%.1fk tok", float64(total)/1000.0)
	default:
		return fmt.Sprintf("%d tok", total)
	}
}

func taskFailureReason(out string) string {
	s := strings.TrimSpace(out)
	for _, prefix := range []string{"错误: 子代理失败: ", "错误: "} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
			break
		}
	}
	return taskSnippet(s, 80)
}

// taskSnippet 将不可信文本剥离 ANSI 与控制字符并折叠为单行，按符文安全截断。
func taskSnippet(text string, limit int) string {
	if text == "" {
		return ""
	}
	stripped := undoDiagEscapeSeq.ReplaceAllString(text, "")
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, stripped)
	collapsed := strings.Join(strings.Fields(clean), " ")
	if limit > 0 {
		return textcut.Cut(collapsed, limit)
	}
	return collapsed
}
