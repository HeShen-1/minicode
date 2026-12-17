package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

// TestUIMCPHelperProcess 供 /mcp 宿主命令测试使用的真实 stdio MCP 子进程。
func TestUIMCPHelperProcess(t *testing.T) {
	if os.Getenv("MINICODE_UI_MCP_HELPER") != "1" {
		return
	}
	switch os.Getenv("UI_MCP_MODE") {
	case "crash_ansi_secret":
		fmt.Fprintf(os.Stderr, "\x1b[31mfatal\x1b[0m secret=%s\n", os.Getenv("SECRET_KEY"))
		os.Exit(1)
	case "slow":
		time.Sleep(10 * time.Second)
		os.Exit(0)
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05"}
		case "tools/list":
			count := 1
			if os.Getenv("UI_MCP_MANY_TOOLS") == "1" {
				count = 5
			}
			tools := make([]map[string]any, 0, count)
			for i := 1; i <= count; i++ {
				tools = append(tools, map[string]any{
					"name":        fmt.Sprintf("tool_%d", i),
					"description": "demo tool",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				})
			}
			result = map[string]any{"tools": tools}
		default:
			result = map[string]any{}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}
	os.Exit(0)
}

func uiMCPServerConfig(name string, extraEnv map[string]string, envVars map[string]string) config.MCPServer {
	env := map[string]string{"MINICODE_UI_MCP_HELPER": "1"}
	for k, v := range extraEnv {
		env[k] = v
	}
	return config.MCPServer{
		Name:      name,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestUIMCPHelperProcess$"},
		Env:       env,
		EnvVars:   envVars,
		TimeoutMS: 5000,
	}
}

func TestUIHostMCPCommandsAndDiagnostics(t *testing.T) {
	const secret = "ui-mcp-secret-998877"
	t.Setenv("UI_MCP_TEST_SECRET", secret)

	cfg := config.RuntimeConfig{
		Base: t.TempDir(),
		Mode: permission.ModeDefault,
		MCP: config.MCPConfig{
			Allow: []string{"docs"},
			Servers: map[string]config.MCPServer{
				"docs":   uiMCPServerConfig("docs", nil, nil),
				"many":   uiMCPServerConfig("many", map[string]string{"UI_MCP_MANY_TOOLS": "1"}, nil),
				"broken": uiMCPServerConfig("broken", map[string]string{"UI_MCP_MODE": "crash_ansi_secret"}, map[string]string{"SECRET_KEY": "UI_MCP_TEST_SECRET"}),
			},
		},
	}
	engine := runner.New(cfg, nil, sessions.New(t.TempDir()))
	defer engine.Close()
	host := uiHost{engine: engine, lang: i18n.LangEN}

	// 1) 未发现前列出所有已配置服务：stopped + auto/ask + not discovered。
	out, err := host.mcp(context.Background(), "")
	if err != nil {
		t.Fatalf("/mcp failed: %v", err)
	}
	for _, want := range []string{
		"broken · stopped · ask · not discovered",
		"docs · stopped · auto · not discovered",
		"many · stopped · ask · not discovered",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("/mcp initial output missing %q:\n%s", want, out)
		}
	}

	// 2) /mcp reconnect 包含失败服务时必须返回错误（而非成功行），且错误文本包含净化脱敏后的状态摘要。
	out, err = host.mcp(context.Background(), "reconnect")
	if err == nil || out != "" {
		t.Fatalf("/mcp reconnect with failing server must return error, got out=%q err=%v", out, err)
	}
	errMsg := err.Error()
	for _, want := range []string{
		"docs · ready · auto · 1 tool (tool_1)",
		"many · ready · ask · 5 tools (tool_1, tool_2, tool_3, tool_4, +1 more)",
		"broken · error · ask",
		"[redacted]",
	} {
		if !strings.Contains(errMsg, want) {
			t.Fatalf("/mcp reconnect error summary missing %q:\n%s", want, errMsg)
		}
	}
	if strings.Contains(errMsg, secret) || strings.Contains(errMsg, "\x1b") {
		t.Fatalf("/mcp reconnect leaked secret or ANSI control bytes: %q", errMsg)
	}

	// 3) /mcp stop <name> 仅停单个服务，/mcp refresh <name> 按别名重连单个健康服务成功，
	// /mcp stop all 停全部运行中服务同时保留 broken 的 error 状态且仍允许后续 reconnect。
	out, err = host.mcp(context.Background(), "stop docs")
	if err != nil || !strings.Contains(out, "docs · idle · auto") {
		t.Fatalf("/mcp stop docs failed: out=%q err=%v", out, err)
	}
	out, err = host.mcp(context.Background(), "refresh docs")
	if err != nil || !strings.Contains(out, "docs · ready · auto") {
		t.Fatalf("/mcp refresh docs failed: out=%q err=%v", out, err)
	}
	out, err = host.mcp(context.Background(), "stop all")
	if err != nil || !strings.Contains(out, "docs · idle") || !strings.Contains(out, "many · idle") || !strings.Contains(out, "broken · error") {
		t.Fatalf("/mcp stop all failed or dropped error state: out=%q err=%v", out, err)
	}
	// /mcp stop all 非终态关闭：之后重连健康服务必须仍然成功。
	out, err = host.mcp(context.Background(), "reconnect docs")
	if err != nil || !strings.Contains(out, "docs · ready · auto") {
		t.Fatalf("/mcp reconnect docs after stop all failed: out=%q err=%v", out, err)
	}

	// 4) 未知服务名与非法子命令/多余参数返回明确错误。
	if _, err := host.mcp(context.Background(), "reconnect nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("expected unknown server error for reconnect nope, got %v", err)
	}
	if _, err := host.mcp(context.Background(), "stop nope"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("expected unknown server error for stop nope, got %v", err)
	}
	for _, badArgs := range []string{"unknown", "stop", "reconnect a b", "stop a b", "refresh a b"} {
		for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
			h := uiHost{engine: engine, lang: lang}
			_, err := h.mcp(context.Background(), badArgs)
			if err == nil || err.Error() != i18n.For(lang).SlashMCPUsage {
				t.Fatalf("lang=%s /mcp %q: got err=%v, want %q", lang, badArgs, err, i18n.For(lang).SlashMCPUsage)
			}
		}
	}
}

func TestUIHostMCPEmptyAndCancellation(t *testing.T) {
	emptyEngine := runner.New(config.RuntimeConfig{Base: t.TempDir(), Mode: permission.ModeDefault}, nil, sessions.New(t.TempDir()))
	defer emptyEngine.Close()
	emptyHost := uiHost{engine: emptyEngine, lang: i18n.LangEN}
	for _, args := range []string{"", "reconnect", "stop all"} {
		out, err := emptyHost.mcp(context.Background(), args)
		if err != nil || out != "" {
			t.Fatalf("empty /mcp %q: got out=%q err=%v", args, out, err)
		}
	}

	slowEngine := runner.New(config.RuntimeConfig{
		Base: t.TempDir(),
		Mode: permission.ModeDefault,
		MCP: config.MCPConfig{
			Servers: map[string]config.MCPServer{
				"slow": uiMCPServerConfig("slow", map[string]string{"UI_MCP_MODE": "slow"}, nil),
			},
		},
	}, nil, sessions.New(t.TempDir()))
	defer slowEngine.Close()
	slowHost := uiHost{engine: slowEngine, lang: i18n.LangEN}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	if _, err := slowHost.mcp(ctx, "reconnect slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on canceled /mcp reconnect, got %v", err)
	}
}

func TestFormatMCPStatusesSanitizesInline(t *testing.T) {
	out := formatMCPStatuses([]mcp.Status{{
		Name:       "srv\x1b[31m\nnext",
		State:      "error",
		Discovered: true,
		Allowed:    false,
		Tools:      []mcp.ToolInfo{{Name: "t\x1b]52;c;xx\x07\r\n1"}},
		Err:        "boom\x1b[31m\nline2",
	}})
	if strings.ContainsAny(out, "\x1b\x07\r\n") {
		t.Fatalf("formatMCPStatuses leaked control/ANSI/newline chars: %q", out)
	}
	if !strings.Contains(out, "srv next") || !strings.Contains(out, "boom line2") {
		t.Fatalf("unexpected sanitized output: %q", out)
	}
}
