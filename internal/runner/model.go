package runner

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"net/http/httptrace"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/sessions"
)

type turnModel struct{ t *turn }

// nextParentAttempt 为父主回合/压缩/重试分配唯一尝试号，并更新父模型定位 t.position.Attempt。
func (t *turn) nextParentAttempt() sessions.AuditPosition {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.attemptSeq++
	t.position.Attempt = t.attemptSeq
	return t.position
}

// nextSubagentAttempt 为子代理物理请求分配唯一尝试号，但不改写父模型定位 t.position.Attempt，
// 保证并发子代理的 .request.json 命名唯一且父工具审计始终归属到发起该调用的父模型尝试。
func (t *turn) nextSubagentAttempt() sessions.AuditPosition {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.attemptSeq++
	pos := t.position
	pos.Attempt = t.attemptSeq
	return pos
}

func (t *turn) currentPosition() sessions.AuditPosition {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.position
}

func (t *turn) buildRequestAuditPreview(pos sessions.AuditPosition, kind sessions.UsageCallKind, subagentCallID string, sel config.Selection, configSources, instructionSources []string, system string, schemas []llm.ToolInfo, msgs []llm.Message) sessions.RequestAuditEvent {
	cfg := t.engine.cfg
	preview := sessions.RequestAuditEvent{
		AuditPosition: pos, CallKind: kind, SubagentCallID: subagentCallID,
		Model: sel.Model, RedactedEndpoint: sel.BaseURL,
		ConfigSources: configSources, InstructionSources: instructionSources, SystemPromptBytes: len(system),
		SystemPromptDigest: digest([]byte(system)), MessageCount: len(msgs), CaptureMode: sessions.CapturePreview,
		EffectiveOptions: map[string]any{"permission_mode": cfg.Mode, "language": cfg.Language, "project_trusted": cfg.Trusted,
			"project_diagnostics": cfg.Warnings},
	}
	if schemasJSON, err := json.Marshal(schemas); err == nil {
		preview.ToolSchemaDigest = digest(schemasJSON)
	}
	for _, schema := range schemas {
		preview.ToolSchemaNames = append(preview.ToolSchemaNames, schema.Name)
	}
	for _, msg := range msgs {
		preview.MessageOrder = append(preview.MessageOrder, msg.Role)
		for _, block := range msg.Blocks {
			if block.Image != nil {
				preview.AttachmentBytes = append(preview.AttachmentBytes, attachmentSize(block.Image))
			}
		}
	}
	return preview
}

func (m turnModel) begin(ctx context.Context, system string, schemas []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (context.Context, llm.LanguageModel) {
	t := m.t
	t.flushText()
	cfg := t.engine.cfg
	kind := sessions.UsageMain
	instructionSources := t.instructionSources
	switch {
	case t.compacting:
		kind = sessions.UsageCompact
		instructionSources = []string{"built-in compaction prompt"}
	case t.mainCalled:
		kind = sessions.UsageRetry
	case t.continuation:
		kind = sessions.UsageContinuation
	}
	if !t.compacting {
		t.mainCalled = true
	}
	pos := t.nextParentAttempt()
	preview := t.buildRequestAuditPreview(pos, kind, "", cfg.Selection, cfg.Sources, instructionSources, system, schemas, msgs)
	var captured atomic.Pointer[llm.RequestCapture]
	var sent atomic.Bool
	if t.engine.rec.Path() != "" {
		ctx = llm.WithRequestObserver(ctx, func(c llm.RequestCapture) { captured.Store(&c) })
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			WroteRequest: func(info httptrace.WroteRequestInfo) { sent.Store(info.Err == nil) },
		})
	}
	ctx = llm.WithRetryNotify(ctx, func(n llm.RetryNotice) {
		preview.AuditPosition = t.nextParentAttempt()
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
			maps.Copy(row.EffectiveOptions, opts)
		}
		t.engine.rec.RequestAudit(row)
		t.addUsage(row.AuditPosition, row.Model, "", record)
	})
	return ctx, llm.Accounted(t.engine.model, string(kind))
}

func (t *turn) recordWireRequest(row *sessions.RequestAuditEvent, capture llm.RequestCapture, sent bool) {
	row.Model, row.RedactedEndpoint = capture.Model, capture.RedactedEndpoint
	row.SystemPromptBytes, row.SystemPromptDigest = capture.SystemPromptBytes, capture.SystemPromptDigest
	row.ToolSchemaNames, row.ToolSchemaDigest = capture.ToolSchemaNames, capture.ToolSchemaDigest
	row.MessageCount, row.MessageOrder = len(capture.MessageOrder), capture.MessageOrder
	maps.Copy(row.EffectiveOptions, capture.EffectiveOptions)
	if !sent {
		// 适配器序列化完成，尚无传输完成证据。
		return
	}
	row.CaptureMode = sessions.CaptureSummary
	path := t.engine.rec.Path()
	if !t.engine.cfg.Capture || path == "" {
		return
	}
	dest := fmt.Sprintf("%s.%d-%d-%d.request.json", strings.TrimSuffix(path, ".jsonl"), row.UserTurn, row.ModelTurn, row.Attempt)
	if err := sessions.WritePrivateCapture(dest, capture.Payload); err != nil {
		t.mu.Lock()
		t.captureErr = err
		t.mu.Unlock()
		return
	}
	row.PrivateCaptureRef = filepath.Base(dest)
	row.CaptureMode = sessions.CaptureSent
}

func (m turnModel) Generate(ctx context.Context, system string, schemas []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (llm.Result, error) {
	ctx, model := m.begin(ctx, system, schemas, msgs, opts)
	return model.Generate(ctx, system, schemas, msgs, opts)
}

func (m turnModel) GenerateStream(ctx context.Context, system string, schemas []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (iter.Seq[llm.StreamEvent], error) {
	t := m.t
	if denied := t.deniedReason(); denied != "" {
		return nil, errors.New(denied)
	}
	limit := t.engine.cfg.Agent.MaxTurns
	if limit > 0 && t.currentPosition().ModelTurn > limit {
		t.modelErr = errTurnBudget
		return nil, errTurnBudget
	}
	ctx, model := m.begin(ctx, system, schemas, msgs, opts)
	seq, err := model.GenerateStream(ctx, system, schemas, msgs, opts)
	if err != nil {
		t.modelErr = err
		return nil, err
	}
	return func(yield func(llm.StreamEvent) bool) {
		var overBudget bool
		for ev := range seq {
			switch ev.Kind {
			case llm.EventDone:
				t.continuation = llm.IsMaxTokensStop(ev.StopReason)
			case llm.EventError:
				t.modelErr = ev.Err
			case llm.EventToolCall:
				if limit > 0 && t.currentPosition().ModelTurn == limit {
					overBudget = true
					t.recordSkippedTool(ev.Call, sessions.ToolInterrupted)
					continue
				}
			}
			if !yield(ev) {
				return
			}
		}
		if overBudget {
			t.modelErr = errTurnBudget
			yield(llm.StreamEvent{Kind: llm.EventError, Err: errTurnBudget})
		}
	}, nil
}

func (t *turn) addUsage(pos sessions.AuditPosition, model, subagentCallID string, record llm.UsageRecord) {
	usage := record.Usage
	row := sessions.UsageAuditEvent{
		AuditPosition: pos, CallKind: sessions.UsageCallKind(record.CallKind), SubagentCallID: subagentCallID,
		Model: model, Cost: sessions.UsageCost{Status: sessions.CostUnknown}, Outcome: sessions.UsageOutcome(record.Outcome),
		Input: knownCount(usage.Input, usage.InputKnown), Output: knownCount(usage.Output, usage.OutputKnown),
		CacheRead: knownCount(usage.CacheRead, usage.CacheReadKnown), CacheWrite: knownCount(usage.CacheCreation, usage.CacheCreationKnown),
	}
	t.engine.stateMu.Lock()
	addUsage(&t.engine.usage, usage)
	t.engine.stateMu.Unlock()
	t.engine.rec.UsageAudit(row)
	t.mu.Lock()
	addUsage(&t.result.Usage, usage)
	snapshot := t.result.Usage
	t.send(Event{Kind: EventUsage, Usage: snapshot})
	t.mu.Unlock()
}

func addUsage(total *llm.Usage, usage llm.Usage) {
	total.Input += usage.Input
	total.Output += usage.Output
	total.CacheRead += usage.CacheRead
	total.CacheCreation += usage.CacheCreation
	total.InputKnown = total.InputKnown || knownCount(usage.Input, usage.InputKnown) != nil
	total.OutputKnown = total.OutputKnown || knownCount(usage.Output, usage.OutputKnown) != nil
	total.CacheReadKnown = total.CacheReadKnown || knownCount(usage.CacheRead, usage.CacheReadKnown) != nil
	total.CacheCreationKnown = total.CacheCreationKnown || knownCount(usage.CacheCreation, usage.CacheCreationKnown) != nil
}

func knownCount(count int, known bool) *int {
	if count > 0 || known {
		return &count
	}
	return nil
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func attachmentSize(img *llm.ImageData) int64 {
	b64 := strings.TrimRight(img.Base64, "=")
	return int64(base64.RawStdEncoding.DecodedLen(len(b64)))
}
