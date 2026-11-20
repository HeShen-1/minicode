package task

import (
	"context"
	"fmt"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/llm"
)

type progressLog struct {
	mu     sync.Mutex
	events []string
}

func (p *progressLog) add(s string) {
	p.mu.Lock()
	p.events = append(p.events, s)
	p.mu.Unlock()
}
func (p *progressLog) Started(id int, _ string) { p.add(fmt.Sprintf("started:%d", id)) }
func (p *progressLog) Turn(id, turn int)        { p.add(fmt.Sprintf("turn:%d:%d", id, turn)) }
func (p *progressLog) Tool(id int, name string, _ map[string]any) {
	p.add(fmt.Sprintf("tool:%d:%s", id, name))
}
func (p *progressLog) Done(id int, _ string, isErr, trunc bool) {
	p.add(fmt.Sprintf("done:%d:%v:%v", id, isErr, trunc))
}
func (p *progressLog) Cancelled(id int) { p.add(fmt.Sprintf("cancelled:%d", id)) }
func (p *progressLog) joined() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.events, ",")
}

// #49:子代理生命周期上报 started → turn → tool → done(含截断标记)。
func TestTaskProgressLifecycle(t *testing.T) {
	log := &progressLog{}
	model := &fakeModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "echo", Input: map[string]any{}}}},
		{Text: strings.Repeat("长", MaxReportRunes+20)},
	}}
	deps := testDeps(model)
	deps.Progress = log
	_, isErr := runTask(t, deps, map[string]any{"prompt": "do it"})
	if isErr {
		t.Fatal("不该失败")
	}
	got := log.joined()
	for _, want := range []string{"started:1", "turn:1:1", "tool:1:echo", "done:1:false:true"} {
		if !strings.Contains(got, want) {
			t.Fatalf("缺 %q: %s", want, got)
		}
	}
}

// blockingModel 等到 ctx 取消才返回,模拟长跑子代理(#49 中断传播)。
type blockingModel struct{}

func (blockingModel) Generate(ctx context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	<-ctx.Done()
	return llm.Result{}, ctx.Err()
}
func (blockingModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, nil
}

// #49:主回合取消 → 子代理一并取消并收口「已取消」。
func TestTaskProgressCancel(t *testing.T) {
	log := &progressLog{}
	deps := testDeps(blockingModel{})
	deps.Progress = log
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	tool := NewTool(deps)
	_, isErr := tool.Run(ctx, map[string]any{"prompt": "long running"})
	if !isErr {
		t.Fatal("取消应出错")
	}
	got := log.joined()
	if !strings.Contains(got, "started:1") || !strings.Contains(got, "cancelled:1") {
		t.Fatalf("应有 started + cancelled: %s", got)
	}
}
