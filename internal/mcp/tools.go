package mcp

import (
	"context"
	"fmt"
	"sort"

	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

// ToolDefs 把远端工具转成内置 Registry 同款的 tools.Tool(#57):
// 命名 mcp_<server>_<tool>,描述/输入 schema 进 system prompt 的同一张清单;
// 权限默认 Ask(走 permission.Gate),[mcp].allow 白名单整 server 免问。
func (m *Manager) ToolDefs(gate *permission.Gate) []tools.Tool {
	var out []tools.Tool
	for _, name := range m.Names() {
		server := name
		for _, info := range m.toolsOf(name) {
			ti := info
			toolName := "mcp_" + server + "_" + ti.Name
			props, required := schemaOf(ti.InputSchema)
			out = append(out, tools.Tool{
				Name:        toolName,
				Description: "[mcp:" + server + "] " + ti.Description,
				Action:      permission.ActionExecute,
				Properties:  props,
				Required:    required,
				Run: func(_ context.Context, input map[string]any) (string, bool) {
					req := permission.Request{
						Tool: toolName, Action: permission.ActionExecute,
						Command: "mcp:" + server + ":" + ti.Name,
					}
					if m.allowed(server) {
						// 白名单 = 配置即信任:不弹窗,但审计照常落一条 allow。
						gate.RecordAllow(req, "[mcp].allow 白名单放行")
					} else {
						d, reason := gate.Check(req)
						if d == permission.Deny {
							return fmt.Sprintf("错误: MCP 工具被权限拒绝: %s", reason), true
						}
						if d == permission.Ask && !gate.Prompt(req, reason) {
							return fmt.Sprintf("错误: MCP 工具未获批准: %s", reason), true
						}
					}
					text, isErr, err := m.callTool(server, ti.Name, input)
					if err != nil {
						return fmt.Sprintf("错误: MCP %s/%s 调用失败: %v", server, ti.Name, err), true
					}
					// 与内置工具同一截断口径(#57):MaxToolLines/Chars 走 history.Truncate。
					return history.Truncate(text), isErr
				},
			})
		}
	}
	return out
}

// schemaOf 从 MCP inputSchema 抽 JSON Schema properties 与 required;
// 无 schema 给一个自由 object,模型仍可调用。
func schemaOf(schema map[string]any) (map[string]any, []string) {
	props := map[string]any{}
	var required []string
	if schema == nil {
		return props, required
	}
	if p, ok := schema["properties"].(map[string]any); ok {
		props = p
	}
	if r, ok := schema["required"].([]any); ok {
		for _, v := range r {
			if s, ok := v.(string); ok {
				required = append(required, s)
			}
		}
	} else if r, ok := schema["required"].([]string); ok {
		required = append(required, r...)
	}
	sort.Strings(required)
	return props, required
}
