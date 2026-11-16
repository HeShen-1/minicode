// Package tools:agent 的"手"。Tool 同时携带说明书(schema)和实现(Run),
// 由 Registry 按名字接起来。错误不是异常,是回传给模型的输入(stage-1 笔记),
// 外加从 crush 学来的 runToolSafely:panic 也转成错误结果,不终结 agent。
package tools

import (
	"context"
	"fmt"

	"github.com/HeShen-1/mini-agent/internal/permission"
)

// Tool = 说明书 + 实现。Run 返回 (结果文本, 是否出错)。
// Action 是工具自报的权限动作(#17,crush 形状):权限粒度跟着声明走,
// permission 包不懂工具——read_file→read,write_file→write,run_command→execute。
type Tool struct {
	Name        string
	Description string
	Action      permission.Action
	Properties  map[string]any // JSON Schema properties
	Required    []string
	Run         func(ctx context.Context, input map[string]any) (string, bool)
}

// Registry 按名字分发工具调用;order 保住注册顺序(日志与测试稳定)。
type Registry struct {
	byName map[string]Tool
	order  []string
}

func NewRegistry(ts ...Tool) *Registry {
	r := &Registry{byName: make(map[string]Tool, len(ts))}
	for _, t := range ts {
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
	return t.Run(ctx, input)
}
