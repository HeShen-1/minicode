package runner

import (
	"context"
	"fmt"
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

// ensureMCPDiscovered 在首个回合工具注册前惰性发现全部 MCP 工具清单，仅执行一次；
// 单服务失败只写入该服务状态而不中断本轮，ctx 取消则保留未发现标记以便后续重试。
func (e *Engine) ensureMCPDiscovered(ctx context.Context) error {
	if e.mcp == nil {
		return nil
	}
	e.stateMu.RLock()
	done := e.mcpDiscovered
	e.stateMu.RUnlock()
	if done {
		return nil
	}
	if err := e.mcp.DiscoverContext(ctx); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	e.stateMu.Lock()
	e.mcpDiscovered = true
	e.stateMu.Unlock()
	return nil
}

// mcpTools 构造本轮注册给 Agent 的 MCP 工具，并在存在更严格 CommandCeiling 时双重把关。
func (t *turn) mcpTools() []tools.Tool {
	e := t.engine
	if e.mcp == nil {
		return nil
	}
	defs := e.mcp.ToolDefs(e.gate)
	if len(defs) == 0 || e.ceiling == nil || e.cfg.Mode == e.cfg.CommandCeiling {
		return defs
	}
	allowSet := make(map[string]bool, len(e.cfg.MCP.Allow))
	for _, name := range e.cfg.MCP.Allow {
		allowSet[name] = true
	}
	for i := range defs {
		tool := defs[i]
		server, remote := splitMCPToolName(tool.Name, tool.Description, e.cfg.MCP.Servers)
		trusted := allowSet[server]
		baseRun := tool.Run
		tool.Run = func(ctx context.Context, args map[string]any) (string, bool) {
			// 未信任项目或更严格命令上限（如 plan）绝不得被 MCP 工具绕过；
			// 若 ceiling 直接拒绝或比当前档位更严，先经 ceiling 门禁并落审计。
			req := permission.Request{
				MCP:     true,
				Trusted: trusted,
				Tool:    tool.Name,
				Action:  permission.ActionExecute,
				Command: "mcp:" + server + ":" + remote,
			}
			ceilingDec := permission.Decide(e.cfg.CommandCeiling, e.cfg.Rules, req)
			gateDec := permission.Decide(e.cfg.Mode, e.cfg.Rules, req)
			if ceilingDec == permission.Deny || (gateDec == permission.Allow && ceilingDec != permission.Allow) {
				if d, reason, _ := e.ceiling.CheckV2(ctx, req); d != permission.Allow {
					return fmt.Sprintf("错误: MCP 工具未获批准: %s", reason), true
				}
			}
			return baseRun(ctx, args)
		}
		defs[i] = tool
	}
	return defs
}

func splitMCPToolName(toolName, desc string, servers map[string]config.MCPServer) (string, string) {
	if rest, ok := strings.CutPrefix(desc, "[mcp:"); ok {
		if server, _, found := strings.Cut(rest, "] "); found {
			if _, exists := servers[server]; exists {
				return server, strings.TrimPrefix(toolName, "mcp_"+server+"_")
			}
		}
	}
	best := ""
	for name := range servers {
		prefix := "mcp_" + name + "_"
		if strings.HasPrefix(toolName, prefix) && len(name) > len(best) {
			best = name
		}
	}
	if best != "" {
		return best, strings.TrimPrefix(toolName, "mcp_"+best+"_")
	}
	trimmed := strings.TrimPrefix(toolName, "mcp_")
	server, remote, _ := strings.Cut(trimmed, "_")
	return server, remote
}

// MCPStatuses 返回全部已配置 MCP 服务的结构化快照（含状态、放行标识、工具清单与脱敏诊断）。
func (e *Engine) MCPStatuses() []mcp.Status {
	if e.mcp == nil {
		return nil
	}
	return e.mcp.Status()
}

// MCPStatus 返回精简的 MCP 服务状态文本列表（兼容既有调用方）。
func (e *Engine) MCPStatus() []string {
	statuses := e.MCPStatuses()
	if len(statuses) == 0 {
		return nil
	}
	out := make([]string, 0, len(statuses))
	for _, st := range statuses {
		line := fmt.Sprintf("%s: %s (%d tools)", st.Name, st.State, len(st.Tools))
		if st.Err != "" {
			line += " · " + st.Err
		}
		out = append(out, line)
	}
	return out
}

// ReconnectMCP 重连指定 MCP 服务（name 为空时重连全部）并刷新工具清单。
func (e *Engine) ReconnectMCP(ctx context.Context, name string) error {
	if e.mcp == nil {
		if name != "" {
			return fmt.Errorf("unknown MCP server %q", name)
		}
		return nil
	}
	err := e.mcp.ReconnectContext(ctx, name)
	if name == "" && ctx.Err() == nil {
		e.stateMu.Lock()
		e.mcpDiscovered = true
		e.stateMu.Unlock()
	}
	return err
}

// StopMCP 停止指定 MCP 服务（name 为空时停止全部）。
func (e *Engine) StopMCP(name string) error {
	if e.mcp == nil {
		if name != "" {
			return fmt.Errorf("unknown MCP server %q", name)
		}
		return nil
	}
	return e.mcp.StopServer(name)
}
