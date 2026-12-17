package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/textcut"
	"github.com/HeShen-1/minicode/internal/ui"
)

const (
	mcpToolPreviewLimit = 4
	mcpDiagMaxRunes     = 160
)

// mcp 处理 /mcp 及其子命令（状态查询、reconnect/refresh 重连刷新、stop 停止服务），
// 全部服务名、工具名与错误诊断均在渲染前经 ui.SanitizeInline 净化。
func (h uiHost) mcp(ctx context.Context, args string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	msg := i18n.For(h.currentLang())
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return formatMCPStatuses(h.engine.MCPStatuses()), nil
	}

	switch strings.ToLower(fields[0]) {
	case "reconnect", "refresh":
		if len(fields) > 2 {
			return "", errors.New(msg.SlashMCPUsage)
		}
		target := ""
		if len(fields) == 2 {
			target = fields[1]
		}
		statuses := h.engine.MCPStatuses()
		if len(statuses) == 0 {
			if target != "" {
				return "", fmt.Errorf("unknown MCP server %q", ui.SanitizeInline(target))
			}
			return "", nil
		}
		if target != "" && !hasMCPStatus(statuses, target) {
			return "", fmt.Errorf("unknown MCP server %q", ui.SanitizeInline(target))
		}
		err := h.engine.ReconnectMCP(ctx, target)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		updated := filterMCPStatuses(h.engine.MCPStatuses(), target)
		summary := formatMCPStatuses(updated)
		if err != nil {
			if summary != "" {
				return "", errors.New(summary)
			}
			return "", errors.New(ui.SanitizeInline(err.Error()))
		}
		return summary, nil

	case "stop":
		if len(fields) != 2 {
			return "", errors.New(msg.SlashMCPUsage)
		}
		target := fields[1]
		if strings.EqualFold(target, "all") {
			if len(h.engine.MCPStatuses()) == 0 {
				return "", nil
			}
			if err := h.engine.StopMCP(""); err != nil {
				return "", errors.New(ui.SanitizeInline(err.Error()))
			}
			return formatMCPStatuses(h.engine.MCPStatuses()), nil
		}
		if err := h.engine.StopMCP(target); err != nil {
			return "", errors.New(ui.SanitizeInline(err.Error()))
		}
		return formatMCPStatuses(filterMCPStatuses(h.engine.MCPStatuses(), target)), nil

	default:
		return "", errors.New(msg.SlashMCPUsage)
	}
}

func hasMCPStatus(statuses []mcp.Status, name string) bool {
	for _, st := range statuses {
		if st.Name == name {
			return true
		}
	}
	return false
}

func filterMCPStatuses(statuses []mcp.Status, target string) []mcp.Status {
	if target == "" {
		return statuses
	}
	for _, st := range statuses {
		if st.Name == target {
			return []mcp.Status{st}
		}
	}
	return nil
}

func formatMCPStatuses(statuses []mcp.Status) string {
	if len(statuses) == 0 {
		return ""
	}
	lines := make([]string, 0, len(statuses))
	for _, st := range statuses {
		name := ui.SanitizeInline(st.Name)
		state := ui.SanitizeInline(st.State)
		if state == "" {
			state = "stopped"
		}
		badge := "ask"
		if st.Allowed {
			badge = "auto"
		}
		parts := []string{name, state, badge, formatMCPToolsSummary(st)}
		if diag := strings.TrimSpace(ui.SanitizeInline(st.Err)); diag != "" {
			parts = append(parts, "error: "+textcut.Cut(diag, mcpDiagMaxRunes))
		}
		lines = append(lines, strings.Join(parts, " · "))
	}
	return strings.Join(lines, "\n")
}

func formatMCPToolsSummary(st mcp.Status) string {
	n := len(st.Tools)
	if n == 0 {
		if !st.Discovered && st.State == "stopped" {
			return "not discovered"
		}
		return "0 tools"
	}
	limit := min(n, mcpToolPreviewLimit)
	names := make([]string, 0, limit+1)
	for _, tool := range st.Tools[:limit] {
		names = append(names, ui.SanitizeInline(tool.Name))
	}
	if n > limit {
		names = append(names, fmt.Sprintf("+%d more", n-limit))
	}
	unit := "tools"
	if n == 1 {
		unit = "tool"
	}
	return fmt.Sprintf("%d %s (%s)", n, unit, strings.Join(names, ", "))
}
