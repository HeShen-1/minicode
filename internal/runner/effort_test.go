package runner

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
)

type optsCaptureModel struct {
	mu   sync.Mutex
	last map[string]any
}

func (m *optsCaptureModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, opts map[string]any) (llm.Result, error) {
	m.record(opts)
	return llm.Result{Text: "ok"}, nil
}

func (m *optsCaptureModel) GenerateStream(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, opts map[string]any) (iter.Seq[llm.StreamEvent], error) {
	m.record(opts)
	return func(yield func(llm.StreamEvent) bool) {
		if !yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"}) {
			return
		}
		yield(llm.StreamEvent{Kind: llm.EventDone, StopReason: "stop"})
	}, nil
}

func (m *optsCaptureModel) record(opts map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last = maps.Clone(opts)
}

func (m *optsCaptureModel) lastOpts() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.last)
}

func TestEngineEffortLifecycleAndProtocolMapping(t *testing.T) {
	base := t.TempDir()
	rec := sessions.New(t.TempDir())
	defer rec.Close()

	model := &optsCaptureModel{}
	cfg := config.RuntimeConfig{
		Base:      base,
		Mode:      permission.ModeDefault,
		Selection: config.Selection{Name: "anthropic", Protocol: "anthropic", Model: "claude-sonnet-4-6"},
		Agent:     config.AgentSpec{PromptCache: true, MaxTokens: 4096},
		ProviderChoices: []config.ProviderChoice{
			{Alias: "anthropic", Protocol: "anthropic", Model: "claude-sonnet-4-6", Active: true},
		},
	}
	engine := New(cfg, model, rec)

	if got := engine.Effort(); got != "off" {
		t.Fatalf("initial Effort() = %q, want off", got)
	}

	// Anthropic + SetEffort("high") → thinking=true, thinking_budget=3072，且保留 prompt_cache 与 max_tokens。
	lvl, err := engine.SetEffort("HIGH")
	if err != nil || lvl != "high" || engine.Effort() != "high" || engine.Config().Effort != "high" {
		t.Fatalf("SetEffort(HIGH) = (%q, %v), Effort()=%q", lvl, err, engine.Effort())
	}
	if res := engine.RunTurn(t.Context(), TurnRequest{Prompt: "hello"}, nil, nil); res.Outcome != TurnOK {
		t.Fatalf("anthropic high turn failed: %+v", res)
	}
	opts := model.lastOpts()
	if opts["thinking"] != true || opts["thinking_budget"] != 3072 ||
		opts["prompt_cache"] != true || opts["max_tokens"] != 4096 {
		t.Fatalf("anthropic high opts = %v", opts)
	}
	if _, hasRE := opts["reasoning_effort"]; hasRE {
		t.Fatalf("anthropic must not receive reasoning_effort: %v", opts)
	}

	// 非法 effort 报错且不改现有状态。
	if _, err := engine.SetEffort("invalid"); err == nil {
		t.Fatal("SetEffort(invalid) must return error")
	}
	if got := engine.Effort(); got != "high" {
		t.Fatalf("invalid SetEffort mutated state to %q, want high", got)
	}

	// 切换到 OpenAI-compat 协议，保留当前 effort="high"，发送 reasoning_effort="high"。
	oaiCfg := cfg
	oaiCfg.Selection = config.Selection{Name: "openai", Protocol: "openai-compat", Model: "gpt-5"}
	oaiCfg.ProviderChoices = []config.ProviderChoice{
		{Alias: "openai", Protocol: "openai-compat", Model: "gpt-5", Models: []string{"gpt-5", "gpt-4.1"}, Active: true},
	}
	engine.SetModel(oaiCfg, model)
	oaiCfg.ProviderChoices[0].Models[0] = "caller-mutated"

	// 验证 Config().ProviderChoices 及其 Models 是深拷贝，外部篡改不影响 Engine。
	snapshot := engine.Config()
	if len(snapshot.ProviderChoices) != 1 || snapshot.ProviderChoices[0].Alias != "openai" ||
		len(snapshot.ProviderChoices[0].Models) != 2 || snapshot.ProviderChoices[0].Models[0] != "gpt-5" {
		t.Fatalf("SetModel did not deep-copy ProviderChoices: %+v", snapshot.ProviderChoices)
	}
	snapshot.ProviderChoices[0].Alias = "mutated"
	snapshot.ProviderChoices[0].Models[0] = "mutated-model"
	after := engine.Config()
	if after.ProviderChoices[0].Alias != "openai" || after.ProviderChoices[0].Models[0] != "gpt-5" {
		t.Fatal("Config().ProviderChoices returned aliased slice")
	}

	if res := engine.RunTurn(t.Context(), TurnRequest{Prompt: "hello openai"}, nil, nil); res.Outcome != TurnOK {
		t.Fatalf("openai high turn failed: %+v", res)
	}
	opts = model.lastOpts()
	if opts["reasoning_effort"] != "high" || opts["max_tokens"] != 4096 {
		t.Fatalf("openai high opts = %v", opts)
	}
	for _, forbidden := range []string{"thinking", "thinking_budget", "prompt_cache"} {
		if _, exists := opts[forbidden]; exists {
			t.Fatalf("openai-compat must not receive %s: %v", forbidden, opts)
		}
	}

	// SetEffort("off") 后，两种协议均不发送 thinking 或 reasoning_effort。
	if lvl, err := engine.SetEffort("off"); err != nil || lvl != "off" || engine.Effort() != "off" {
		t.Fatalf("SetEffort(off) = (%q, %v)", lvl, err)
	}
	if res := engine.RunTurn(t.Context(), TurnRequest{Prompt: "openai off"}, nil, nil); res.Outcome != TurnOK {
		t.Fatalf("openai off turn failed: %+v", res)
	}
	opts = model.lastOpts()
	if _, hasRE := opts["reasoning_effort"]; hasRE {
		t.Fatalf("openai off must not send reasoning_effort: %v", opts)
	}

	engine.SetModel(cfg, model)
	if res := engine.RunTurn(t.Context(), TurnRequest{Prompt: "anthropic off"}, nil, nil); res.Outcome != TurnOK {
		t.Fatalf("anthropic off turn failed: %+v", res)
	}
	opts = model.lastOpts()
	for _, key := range []string{"thinking", "thinking_budget", "reasoning_effort"} {
		if _, exists := opts[key]; exists {
			t.Fatalf("anthropic off must not send %s: %v", key, opts)
		}
	}
}

func TestEngineEffortConcurrentAccessRace(t *testing.T) {
	base := t.TempDir()
	rec := sessions.New(t.TempDir())
	defer rec.Close()

	model := &optsCaptureModel{}
	engine := New(config.RuntimeConfig{
		Base:      base,
		Mode:      permission.ModeDefault,
		Selection: config.Selection{Name: "openai", Protocol: "openai-compat", Model: "gpt-5"},
	}, model, rec)

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 8 {
			_ = engine.RunTurn(t.Context(), TurnRequest{Prompt: "ping"}, nil, nil)
		}
	}()
	go func() {
		defer wg.Done()
		levels := []string{"low", "medium", "high", "xhigh", "max", "off"}
		for i := range 24 {
			if _, err := engine.SetEffort(levels[i%len(levels)]); err != nil {
				t.Errorf("SetEffort: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 40 {
			_ = engine.Effort()
			_ = engine.Config()
		}
	}()
	wg.Wait()
}

func TestEngineAnthropicEffortMaxTokensWireConstraint(t *testing.T) {
	cases := []struct {
		name          string
		agentMax      int
		effort        string
		wantBudget    int
		wantMaxTokens int
	}{
		{"max effort with default max_tokens", 0, "max", 12288, 20480},
		{"high effort with explicit low max_tokens", 2048, "high", 3072, 5120},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEST_ANTHROPIC_TOKEN", "sk-test-token")
			var rawBody []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rawBody, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"role\":\"assistant\",\"usage\":{\"input_tokens\":1}}}\n\n"+
					"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
					"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n"+
					"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
					"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n"+
					"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			}))
			t.Cleanup(srv.Close)

			provider, err := llm.NewProvider("anthropic", "claude-sonnet-4-6", srv.URL, "TEST_ANTHROPIC_TOKEN", llm.WithRetries(0))
			if err != nil {
				t.Fatal(err)
			}
			rec := sessions.New(t.TempDir())
			defer rec.Close()

			engine := New(config.RuntimeConfig{
				Base:      t.TempDir(),
				Mode:      permission.ModeDefault,
				Selection: config.Selection{Name: "anthropic", Protocol: "anthropic", Model: "claude-sonnet-4-6", BaseURL: srv.URL},
				Agent:     config.AgentSpec{PromptCache: true, MaxTokens: tc.agentMax},
			}, provider, rec)
			if _, err := engine.SetEffort(tc.effort); err != nil {
				t.Fatal(err)
			}

			res := engine.RunTurn(t.Context(), TurnRequest{Prompt: "think carefully"}, nil, nil)
			if res.Outcome != TurnOK {
				t.Fatalf("RunTurn failed: %+v", res)
			}

			var wire struct {
				MaxTokens int `json:"max_tokens"`
				Thinking  struct {
					Type         string `json:"type"`
					BudgetTokens int    `json:"budget_tokens"`
				} `json:"thinking"`
			}
			if err := json.Unmarshal(rawBody, &wire); err != nil {
				t.Fatalf("unmarshal wire payload: %v", err)
			}
			if wire.Thinking.Type != "enabled" || wire.Thinking.BudgetTokens != tc.wantBudget {
				t.Fatalf("wire thinking = %+v, want enabled/%d", wire.Thinking, tc.wantBudget)
			}
			if wire.MaxTokens != tc.wantMaxTokens || wire.MaxTokens <= wire.Thinking.BudgetTokens {
				t.Fatalf("wire max_tokens = %d (budget=%d), want %d", wire.MaxTokens, wire.Thinking.BudgetTokens, tc.wantMaxTokens)
			}

			// 校验 RequestAuditEvent.EffectiveOptions 也同步记录真实线缆上的 max_tokens 与 thinking。
			f, err := os.Open(rec.Path())
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			audit, err := sessions.ReadAudit(f, res.SessionID, 1)
			if err != nil || len(audit.Requests) != 1 {
				t.Fatalf("ReadAudit = (%+v, %v), want 1 request", audit, err)
			}
			eff := audit.Requests[0].EffectiveOptions
			if eff["max_tokens"] != float64(tc.wantMaxTokens) {
				t.Fatalf("audit EffectiveOptions[max_tokens] = %v (%T), want %d", eff["max_tokens"], eff["max_tokens"], tc.wantMaxTokens)
			}
			gotThinking, _ := eff["thinking"].(map[string]any)
			if gotThinking["type"] != "enabled" || gotThinking["budget_tokens"] != float64(tc.wantBudget) {
				t.Fatalf("audit EffectiveOptions[thinking] = %v, want enabled/%d", eff["thinking"], tc.wantBudget)
			}
		})
	}
}
