package runner

import (
	"context"
	"io"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

type compactor struct {
	t       *turn
	history *history.TurnCompactor
	budget  history.ContextBudget
}

func newCompactor(t *turn) *compactor {
	cfg := t.engine.cfg
	return &compactor{t: t, history: history.NewTurnCompactor(t.engine.rec),
		budget: history.ContextBudget{WindowTokens: config.ContextWindowFor(cfg.Selection.Model), OutputReserve: cfg.Agent.MaxTokens}}
}

func (c *compactor) observe(ctx context.Context) context.Context {
	return history.WithCompactionObserver(ctx, func(record history.CompactionRecord) {
		if record.Fallback == "below_threshold" {
			return
		}
		row := sessions.CompactionAuditEvent{
			AuditPosition: c.t.currentPosition(), TriggerReason: record.TriggerReason, ThresholdTokens: record.ThresholdTokens,
			TokensBefore: record.TokensBefore, TokensAfter: record.TokensAfter, TokenCountSource: sessions.TokenCountSource(record.TokenCountSource),
			PreservedToolCallGroups: record.PreservedToolCallGroups, SummaryStatus: record.SummaryStatus, Fallback: record.Fallback,
		}
		if record.Replaced != nil {
			row.Replaced = &sessions.AuditMessageRange{From: record.Replaced.From, To: record.Replaced.To}
		}
		c.t.engine.rec.CompactionAudit(row)
		c.t.publish(Event{Kind: EventCompaction, Compaction: &row})
	})
}

func (c *compactor) beforeTurn(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, system string, registry *tools.Registry) {
	if len(*messages) < 2 || ctx.Err() != nil {
		return
	}
	budget := c.budget
	budget.System = system
	for _, name := range registry.Names() {
		tool, _ := registry.Get(name)
		budget.Tools = append(budget.Tools, llm.ToolInfo{Name: name, Description: tool.Description, Properties: tool.Properties, Required: tool.Required})
	}
	c.t.compacting = true
	history.MaybeCompact(c.observe(history.WithContextBudget(ctx, budget)), model, messages, io.Discard, c.t.engine.rec)
	c.t.compacting = false
}

func (c *compactor) CompactAtTurnStart(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message, out io.Writer) bool {
	return c.CompactBeforeRequest(ctx, model, messages, out, "", nil, 0, false)
}

func (c *compactor) CompactBeforeRequest(ctx context.Context, model llm.LanguageModel, messages *[]llm.Message,
	out io.Writer, system string, schemas []llm.ToolInfo, previous int, force bool) bool {
	if ctx.Err() != nil {
		return false
	}
	t := c.t
	if !force {
		t.mu.Lock()
		if limit := t.engine.cfg.Agent.MaxTurns; limit > 0 && t.position.ModelTurn >= limit {
			t.mu.Unlock()
			return false
		}
		t.position.ModelTurn++
		t.position.Attempt = 0
		t.attemptSeq = 0
		t.mu.Unlock()
	}
	t.compacting = true
	ok := c.history.CompactBeforeRequest(c.observe(history.WithContextBudget(ctx, c.budget)), model, messages, out, system, schemas, previous, force)
	t.compacting = false
	return ok
}
