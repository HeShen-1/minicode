// Package tools:agent 的"手"。Tool 同时携带说明书(schema)和实现(Run),
// 由 Registry 按名字接起来。错误不是异常,是回传给模型的输入(stage-1 笔记),
// 外加从 crush 学来的 runToolSafely:panic 也转成错误结果,不终结 agent。
package tools

import (
	"context"
	"fmt"

	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
)

// Tool = 说明书 + 实现。Run 返回 (结果文本, 是否出错)。
// Action 是工具自报的权限动作(#17,crush 形状):权限粒度跟着声明走,
// permission 包不懂工具——read_file→read,write_file→write,run_command→execute。
type Tool struct {
	gate            *permission.Gate
	Name            string
	Description     string
	Action          permission.Action
	ConcurrencySafe bool           // 只读/无状态冲突工具可同轮并发执行(如 read_file/glob/grep/task)
	Properties      map[string]any // JSON Schema properties
	Required        []string
	Run             func(ctx context.Context, input map[string]any) (string, bool)
	RunRich         RichRun // 可选(#64):带附属块的结果;nil = 只有 Run
}

// Registry 按名字分发工具调用;order 保住注册顺序(日志与测试稳定)。
type Registry struct {
	gate   *permission.Gate
	byName map[string]Tool
	order  []string
}

func NewRegistry(ts ...Tool) *Registry {
	r := &Registry{byName: make(map[string]Tool, len(ts))}
	for _, t := range ts {
		if t.gate != nil {
			r.gate = t.gate
		}
		r.byName[t.Name] = t
		r.order = append(r.order, t.Name)
	}
	return r
}

// Names 按注册顺序列出全部工具名。
func (r *Registry) Names() []string { return r.order }

// Get 返回工具定义(说明书 + 实现的载体)。
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.byName[name]
	return t, ok
}

// IsConcurrencySafe 报告工具是否声明了可与同轮其他并发安全工具并行执行。
func (r *Registry) IsConcurrencySafe(name string) bool {
	t, ok := r.byName[name]
	return ok && t.ConcurrencySafe
}

// Run 执行一次工具调用。工具崩溃不终结 agent:
// 报错是模型的输入,不是它的死刑;panic 同样兜底转错误文本。
func (r *Registry) Run(ctx context.Context, name string, input map[string]any) (result string, isErr bool) {
	t, ok := r.byName[name]
	if !ok {
		return fmt.Sprintf("错误: 未知工具 %s", name), true
	}
	defer func() {
		if rec := recover(); rec != nil {
			result, isErr = fmt.Sprintf("错误: 工具 panic: %v", rec), true
		}
	}()
	if err := ctx.Err(); err != nil {
		return canceled(err), true
	}
	return t.Run(r.withGate(ctx), input)
}

// RunRich 是 Tool 的可选扩展(#64):结果除文本外还带附属块(read_file 读图 →
// image 块)。返回块里 Type=tool_result 的语义由 agent 转成 IR:首块文本即
// tool_result 文本,其余 Type=image 的块 ID 留空,agent 回填为本次调用 id,
// 适配器据 ID 把图内嵌进 tool_result(anthropic)或挪进后续 user 消息(openai)。
// nil 或返回空 → 走 Run,行为不变。
type RichRun func(ctx context.Context, input map[string]any) (extra []llm.Block, isErr bool)

// RunBlocks 执行一次工具调用,返回完整结果块:首块是 tool_result 的文本,
// 之后是附属块(image)。工具无 RunRich 时结果只有文本块(与 Run 完全等价)。
func (r *Registry) RunBlocks(ctx context.Context, name string, input map[string]any) (blocks []llm.Block, isErr bool) {
	t, ok := r.byName[name]
	if !ok {
		return []llm.Block{{Type: llm.BlockText, Text: fmt.Sprintf("错误: 未知工具 %s", name)}}, true
	}
	defer func() {
		if rec := recover(); rec != nil {
			blocks, isErr = []llm.Block{{Type: llm.BlockText, Text: fmt.Sprintf("错误: 工具 panic: %v", rec)}}, true
		}
	}()
	ctx = r.withGate(ctx)
	if err := ctx.Err(); err != nil {
		return []llm.Block{{Type: llm.BlockText, Text: canceled(err)}}, true
	}
	if t.RunRich != nil {
		if extra, err := t.RunRich(ctx, input); len(extra) > 0 {
			return extra, err
		}
		// 返回空块(该路径不是图片)→ 回落普通 Run
	}
	if err := ctx.Err(); err != nil {
		return []llm.Block{{Type: llm.BlockText, Text: canceled(err)}}, true
	}
	text, isErr := t.Run(ctx, input)
	return []llm.Block{{Type: llm.BlockText, Text: text}}, isErr
}

func canceled(err error) string { return "工具调用已取消: " + err.Error() }

type gateKey struct{}

// 旧宿主在构造 task 时只传启动档位。在注册表边界把同组工具使用的主门传给子任务。
func (r *Registry) withGate(ctx context.Context) context.Context {
	if r.gate == nil {
		return ctx
	}
	return context.WithValue(ctx, gateKey{}, r.gate)
}

func ParentGate(ctx context.Context) *permission.Gate {
	g, _ := ctx.Value(gateKey{}).(*permission.Gate)
	return g
}

type rawKey struct{}

// WithRawBytes 在截断发生的位置记录原始字节数，每个工具调用独占一个计数器。
func WithRawBytes(ctx context.Context, n *int64) context.Context {
	return context.WithValue(ctx, rawKey{}, n)
}

func RecordRawBytes(ctx context.Context, size int) {
	if n, ok := ctx.Value(rawKey{}).(*int64); ok {
		*n = int64(size)
	}
}

func Truncate(ctx context.Context, text string) string {
	RecordRawBytes(ctx, len(text))
	return history.Truncate(text)
}
