// mcp_view.go — #57:/mcp 面板(server 状态 / 工具清单 / 预热 / 停止)。
// 复用 viewer.go 的全屏 overlay 进出,与 /tasks 同一套骨架。
package main

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

func mcpStatusLines(mgr *mcp.Manager, sel int, msg string) []string {
	status := mgr.Status()
	lines := []string{
		fmt.Sprintf("  MCP server %d 个   ↑↓ 选择 · p 预热 · s 停止 · q 退出", len(status)),
		"",
		"  ⚠ MCP server 是任意代码执行:配置即信任;默认全 Ask 是设计,不是不便。",
		"",
	}
	if msg != "" {
		lines = append(lines, "  ! "+msg, "")
	}
	if len(status) == 0 {
		return append(lines, "  （未配置 MCP server:.minicode.toml 写 [mcp.<名>]）")
	}
	for i, s := range status {
		mark := "  "
		if i == sel {
			mark = "▸ "
		}
		state := s.State
		if s.Err != "" {
			state += " · " + s.Err
		}
		lines = append(lines, fmt.Sprintf("%s%s  [%s]  %d 个工具", mark, s.Name, state, len(s.Tools)))
		for _, t := range s.Tools {
			desc := t.Description
			if len(desc) > 72 {
				desc = desc[:72] + "…"
			}
			lines = append(lines, fmt.Sprintf("      mcp_%s_%s  %s", s.Name, t.Name, desc))
		}
		lines = append(lines, "")
	}
	return lines
}

// runMCPViewer 全屏 MCP 面板:p 预热选中,s 停止选中,q/Esc/⏎ 退出。
func runMCPViewer(s *screen, src *lineSource, mgr *mcp.Manager) {
	events := src.BeginOverlay()
	defer src.EndOverlay()
	out := s.writer()
	s.BeginFullscreen()
	defer s.EndFullscreen()

	sel, msg := 0, ""
	draw := func() {
		s.BeginFrame()
		defer s.EndFrame()
		w, h := src.Width(), src.Height()
		tabs := []viewTab{{Name: "MCP", Lines: mcpStatusLines(mgr, sel, msg)}}
		fmt.Fprint(out, viewerFrame(renderViewer(tabs, 0, 0, w, h)))
	}
	draw()
	nameAt := func(i int) string {
		st := mgr.Status()
		if i >= 0 && i < len(st) {
			return st[i].Name
		}
		return ""
	}
	for ev := range events {
		switch ev.Kind {
		case evUp:
			if sel > 0 {
				sel--
				draw()
			}
		case evDown:
			if sel < len(mgr.Status())-1 {
				sel++
				draw()
			}
		case evEcho:
			switch ev.Text {
			case "p", "P":
				if n := nameAt(sel); n != "" {
					msg = mgr.Preheat(n)
					draw()
				}
			case "s", "S":
				if n := nameAt(sel); n != "" {
					msg = mgr.Stop(n)
					draw()
				}
			case "q", "Q":
				return
			}
		case evEsc, evCtrlC, evLine, evEOF:
			return
		}
	}
}

// mcpSummaryLine /status 总览的一行(#57)。
func mcpSummaryLine(mgr *mcp.Manager) string {
	st := mgr.Status()
	if len(st) == 0 {
		return "MCP: 未配置"
	}
	ready := 0
	for _, s := range st {
		if s.State == "ready" {
			ready++
		}
	}
	return fmt.Sprintf("MCP: %d 个 server(%d 已连接) ·工具 %d", len(st), ready, mcpToolCount(st))
}

func mcpToolCount(st []mcp.Status) int {
	n := 0
	for _, s := range st {
		n += len(s.Tools)
	}
	return n
}

// setupMCP 装配 MCP 工具面(#57):严格加载配置(非法值点名报错)、发现
// 工具清单进注册表,发现完即停进程(真正调用才 spawn)。无配置零开销
// (不启任何进程)。拆自 repl.go 的装配段,零逻辑改动。
func setupMCP(gate *permission.Gate) (*mcp.Manager, []tools.Tool, error) {
	cfg, err := config.LoadMCP()
	if err != nil {
		return nil, nil, err
	}
	mgr := mcp.NewManager(cfg)
	mgr.Discover()
	return mgr, mgr.ToolDefs(gate), nil
}
