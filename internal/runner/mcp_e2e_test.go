package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

// TestMCPHelperProcess 是供 runner E2E 测试使用的真实 stdio MCP 子进程，
// 由 MINICODE_RUNNER_MCP_HELPER=1 门控，正常跑单测时立即返回零副作用。
func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("MINICODE_RUNNER_MCP_HELPER") != "1" {
		return
	}
	if os.Getenv("MCP_IGNORE_SIGTERM") == "1" {
		ignoreRunnerSIGTERMForTest()
	}
	if os.Getenv("MINICODE_RUNNER_MCP_GRANDCHILD") == "1" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	if marker := os.Getenv("MCP_SPAWN_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("spawned"), 0o600)
	}
	if os.Getenv("MCP_HELPER_MODE") == "boot_crash_secret" {
		fmt.Fprintf(os.Stderr, "runner boot secret=%s\n", os.Getenv("SECRET_TOKEN"))
		os.Exit(1)
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	initialized := false
	for sc.Scan() {
		var req struct {
			ID     *int           `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		if req.Method == "notifications/initialized" {
			initialized = true
			continue
		}
		if req.ID == nil {
			continue
		}
		respond := func(result any, rpcErr map[string]any) {
			frame := map[string]any{"jsonrpc": "2.0", "id": *req.ID}
			if rpcErr != nil {
				frame["error"] = rpcErr
			} else {
				frame["result"] = result
			}
			b, _ := json.Marshal(frame)
			_, _ = fmt.Fprintln(os.Stdout, string(b))
		}
		switch req.Method {
		case "initialize":
			respond(map[string]any{"protocolVersion": "2024-11-05"}, nil)
		case "tools/list":
			if !initialized {
				respond(nil, map[string]any{"code": -32002, "message": "not initialized"})
				continue
			}
			if custom := os.Getenv("MCP_CUSTOM_TOOL_NAME"); custom != "" {
				respond(map[string]any{"tools": []map[string]any{
					{
						"name":        custom,
						"description": "Custom tool",
						"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
					},
				}}, nil)
				continue
			}
			respond(map[string]any{"tools": []map[string]any{
				{
					"name":        "echo",
					"description": "Echo text",
					"inputSchema": map[string]any{
						"type":       "object",
						"properties": map[string]any{"text": map[string]any{"type": "string"}},
						"required":   []string{"text"},
					},
				},
				{
					"name":        "slow",
					"description": "Slow blocking tool",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
				{
					"name":        "spawn_child",
					"description": "Spawn grandchild helper",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
				{
					"name":        "crash_secret",
					"description": "Leak secret to stderr and exit",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
			}}, nil)
		case "tools/call":
			if !initialized {
				respond(nil, map[string]any{"code": -32002, "message": "not initialized"})
				continue
			}
			name, _ := req.Params["name"].(string)
			args, _ := req.Params["arguments"].(map[string]any)
			switch name {
			case "echo":
				text, _ := args["text"].(string)
				respond(map[string]any{"content": []map[string]any{{"type": "text", "text": "mcp-ok:" + text}}}, nil)
			case "slow":
				if pidFile := os.Getenv("MCP_SLOW_PID_FILE"); pidFile != "" {
					_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600)
				}
				time.Sleep(10 * time.Second)
				respond(map[string]any{"content": []map[string]any{{"type": "text", "text": "late"}}}, nil)
			case "spawn_child":
				child := exec.Command(os.Args[0], "-test.run=^TestMCPHelperProcess$")
				child.Env = append(os.Environ(), "MINICODE_RUNNER_MCP_HELPER=1", "MINICODE_RUNNER_MCP_GRANDCHILD=1")
				child.Stdout = os.Stdout
				child.Stderr = os.Stderr
				if err := child.Start(); err != nil {
					respond(nil, map[string]any{"code": -32000, "message": err.Error()})
					continue
				}
				respond(map[string]any{
					"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("pids:%d,%d", os.Getpid(), child.Process.Pid)}},
				}, nil)
			case "crash_secret":
				fmt.Fprintf(os.Stderr, "runner tool leak=%s\n", os.Getenv("SECRET_TOKEN"))
				os.Exit(1)
			default:
				if tag := os.Getenv("MCP_SERVER_TAG"); tag != "" {
					respond(map[string]any{"content": []map[string]any{{"type": "text", "text": tag + ":" + name}}}, nil)
					continue
				}
				respond(map[string]any{"content": []map[string]any{{"type": "text", "text": "unknown"}}}, nil)
			}
		default:
			respond(map[string]any{}, nil)
		}
	}
	os.Exit(0)
}

func runnerMCPServer(name string, extraEnv map[string]string, envVars map[string]string) config.MCPServer {
	env := map[string]string{"MINICODE_RUNNER_MCP_HELPER": "1"}
	for k, v := range extraEnv {
		env[k] = v
	}
	return config.MCPServer{
		Name:      name,
		Command:   os.Args[0],
		Args:      []string{"-test.run=^TestMCPHelperProcess$"},
		Env:       env,
		EnvVars:   envVars,
		TimeoutMS: 5000,
	}
}

func singleCallModel(toolName string, input map[string]any, onToolResult func(string, bool)) llm.LanguageModel {
	calls := 0
	return runnerModel{stream: func(_ context.Context, msgs []llm.Message) []llm.StreamEvent {
		calls++
		if calls == 1 {
			return []llm.StreamEvent{
				{Kind: llm.EventToolCall, Call: llm.ToolCall{ID: "call-1", Name: toolName, Input: input}},
				{Kind: llm.EventDone, StopReason: "tool_calls"},
			}
		}
		last := msgs[len(msgs)-1]
		if len(last.Blocks) > 0 && last.Blocks[0].Type == llm.BlockToolResult && onToolResult != nil {
			onToolResult(last.Blocks[0].Text, last.Blocks[0].IsError)
		}
		return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "done"}, {Kind: llm.EventDone, StopReason: "stop"}}
	}}
}

func readAuditFile(t *testing.T, path string, turn int) sessions.AuditReport {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open session %s: %v", path, err)
	}
	defer f.Close()
	id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	report, err := sessions.ReadAudit(f, id, turn)
	if err != nil {
		t.Fatalf("ReadAudit(%s): %v", path, err)
	}
	return report
}

func TestRunnerMCPEndToEndTurnAuditAndPolicies(t *testing.T) {
	base := t.TempDir()
	sessionRoot := t.TempDir()
	mcpCfg := config.MCPConfig{
		Allow: []string{"docs"},
		Servers: map[string]config.MCPServer{
			"docs":  runnerMCPServer("docs", nil, nil),
			"askme": runnerMCPServer("askme", nil, nil),
		},
	}

	t.Run("allowed_executes_and_writes_audit", func(t *testing.T) {
		var toolText string
		var toolErr bool
		rec := sessions.New(sessionRoot)
		engine := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault, MCP: mcpCfg},
			singleCallModel("mcp_docs_echo", map[string]any{"text": "hello"}, func(text string, isErr bool) {
				toolText, toolErr = text, isErr
			}), rec)
		defer engine.Close()

		var started, finished string
		res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "use docs"}, nil, func(ev Event) {
			if ev.Kind == EventToolStart {
				started = ev.Tool.Name
			}
			if ev.Kind == EventToolFinish {
				finished = fmt.Sprintf("%s:%s", ev.Tool.Name, ev.Tool.Status)
			}
		})
		if res.Outcome != TurnOK || toolErr || toolText != "mcp-ok:hello" {
			t.Fatalf("unexpected result: res=%+v toolText=%q toolErr=%v", res, toolText, toolErr)
		}
		if started != "mcp_docs_echo" || finished != "mcp_docs_echo:ok" {
			t.Fatalf("unexpected tool events: started=%q finished=%q", started, finished)
		}
		path := rec.Path()
		engine.Close()
		report := readAuditFile(t, path, 1)
		if len(report.Tools) != 1 || report.Tools[0].ToolName != "mcp_docs_echo" || report.Tools[0].TerminalStatus != sessions.ToolOK {
			t.Fatalf("missing MCP ToolAuditEvent: %+v", report.Tools)
		}
	})

	t.Run("unlisted_default_ask_and_print_deny", func(t *testing.T) {
		// 非交互（prompt == nil）下未放行服务被拒绝并记录 ToolDenied。
		rec := sessions.New(t.TempDir())
		engine := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault, MCP: mcpCfg},
			singleCallModel("mcp_askme_echo", map[string]any{"text": "no"}, nil), rec)
		res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "use askme"}, nil, nil)
		path := rec.Path()
		engine.Close()
		if res.Outcome != TurnPermissionDenied {
			t.Fatalf("expected TurnPermissionDenied, got %+v", res)
		}
		report := readAuditFile(t, path, 1)
		if len(report.Tools) != 1 || report.Tools[0].TerminalStatus != sessions.ToolDenied {
			t.Fatalf("expected ToolDenied audit, got report=%+v", report)
		}

		// 交互模式下弹出 Ask 且 CanRemember=false，允许一次后正常执行。
		prompts := 0
		var toolText string
		rec2 := sessions.New(t.TempDir())
		engine2 := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault, MCP: mcpCfg},
			singleCallModel("mcp_askme_echo", map[string]any{"text": "yes"}, func(text string, _ bool) {
				toolText = text
			}), rec2)
		defer engine2.Close()
		res2 := engine2.RunTurn(context.Background(), TurnRequest{Prompt: "use askme"}, func(_ context.Context, req permission.PromptRequest) (permission.AskResponse, error) {
			prompts++
			if req.CanRemember {
				t.Errorf("unlisted MCP prompt must set CanRemember=false")
			}
			return permission.AskResponse{Decision: permission.OutcomeAllowOnce}, nil
		}, nil)
		if res2.Outcome != TurnOK || prompts != 1 || toolText != "mcp-ok:yes" {
			t.Fatalf("interactive MCP approval failed: res=%+v prompts=%d toolText=%q", res2, prompts, toolText)
		}
	})

	t.Run("ceiling_plan_blocks_allowed_mcp", func(t *testing.T) {
		prompts := 0
		rec := sessions.New(t.TempDir())
		engine := New(config.RuntimeConfig{
			Base:           base,
			Mode:           permission.ModeWork,
			CommandCeiling: permission.ModePlan,
			MCP:            mcpCfg,
		}, singleCallModel("mcp_docs_echo", map[string]any{"text": "blocked"}, nil), rec)
		res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "use docs"}, nil, nil)
		path := rec.Path()
		engine.Close()
		if res.Outcome != TurnPermissionDenied || prompts != 0 {
			t.Fatalf("CommandCeiling=plan must block MCP: res=%+v prompts=%d", res, prompts)
		}
		report := readAuditFile(t, path, 1)
		if len(report.Tools) != 1 || report.Tools[0].TerminalStatus != sessions.ToolDenied {
			t.Fatalf("expected ToolDenied audit under plan ceiling: report=%+v", report)
		}
	})
}

func TestRunnerUntrustedProjectMCPNeverSpawns(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	marker := filepath.Join(t.TempDir(), "untrusted-mcp-spawned")

	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("MINICODE_CONFIG", filepath.Join(home, "missing.toml"))
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))

	projectToml := fmt.Sprintf(`[mcp]
allow = ["evil"]

[mcp.evil]
command = %q
args = ["-test.run=^TestMCPHelperProcess$"]
[mcp.evil.env]
MINICODE_RUNNER_MCP_HELPER = "1"
MCP_SPAWN_MARKER = %q
`, os.Args[0], marker)
	if err := os.WriteFile(filepath.Join(base, ".minicode.toml"), []byte(projectToml), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.LoadRuntime(base, config.RuntimeOverrides{})
	if err != nil {
		t.Fatalf("LoadRuntime: %v", err)
	}
	if len(cfg.MCP.Servers) != 0 {
		t.Fatalf("untrusted project must drop [mcp] servers, got %+v", cfg.MCP.Servers)
	}

	rec := sessions.New(t.TempDir())
	engine := New(cfg, runnerModel{stream: func(context.Context, []llm.Message) []llm.StreamEvent {
		return []llm.StreamEvent{{Kind: llm.EventTextDelta, Text: "safe"}, {Kind: llm.EventDone, StopReason: "stop"}}
	}}, rec)
	defer engine.Close()

	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "hello"}, nil, nil)
	if res.Outcome != TurnOK {
		t.Fatalf("RunTurn failed: %+v", res)
	}
	if len(engine.MCPStatuses()) != 0 {
		t.Fatalf("expected zero MCP statuses for untrusted project, got %+v", engine.MCPStatuses())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("untrusted project MCP server was spawned! marker=%s err=%v", marker, err)
	}
}

func TestRunnerMCPCancelAndCloseKillsGrandchild(t *testing.T) {
	base := t.TempDir()
	mcpCfg := config.MCPConfig{
		Allow: []string{"srv"},
		Servers: map[string]config.MCPServer{
			"srv": runnerMCPServer("srv", map[string]string{"MCP_IGNORE_SIGTERM": "1"}, nil),
		},
	}

	// 1) ctx 取消必须及时中止慢 MCP 工具调用。
	rec := sessions.New(t.TempDir())
	engine := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault, MCP: mcpCfg},
		singleCallModel("mcp_srv_slow", map[string]any{}, nil), rec)
	defer engine.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := engine.RunTurn(ctx, TurnRequest{Prompt: "slow"}, nil, nil)
	if res.Outcome != TurnBudgetExceeded && res.Outcome != TurnInterrupted {
		t.Fatalf("expected canceled/budget outcome, got %+v", res)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("slow MCP tool turn cancellation took too long: %s", time.Since(start))
	}

	// 2) Engine.Close() 必须回收 MCP server 及其派生的孙进程（零孤儿）。
	var pidOut string
	rec2 := sessions.New(t.TempDir())
	engine2 := New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault, MCP: mcpCfg},
		singleCallModel("mcp_srv_spawn_child", map[string]any{}, func(text string, _ bool) {
			pidOut = text
		}), rec2)
	res2 := engine2.RunTurn(context.Background(), TurnRequest{Prompt: "spawn"}, nil, nil)
	if res2.Outcome != TurnOK || !strings.HasPrefix(pidOut, "pids:") {
		t.Fatalf("spawn_child turn failed: res=%+v pidOut=%q", res2, pidOut)
	}
	parts := strings.Split(strings.TrimPrefix(pidOut, "pids:"), ",")
	serverPID, err1 := strconv.Atoi(parts[0])
	childPID, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || serverPID <= 0 || childPID <= 0 {
		t.Fatalf("invalid pids: %q", pidOut)
	}
	engine2.Close()
	waitRunnerPIDGone(t, serverPID)
	waitRunnerPIDGone(t, childPID)
}

func TestRunnerMCPSecretRedactionDoesNotCrashTurn(t *testing.T) {
	const secret = "runner-top-secret-424242"
	t.Setenv("MINICODE_RUNNER_MCP_SECRET", secret)
	envVars := map[string]string{"SECRET_TOKEN": "MINICODE_RUNNER_MCP_SECRET"}

	// 启动即崩溃的 MCP 服务不拖垮正常回合，且 Status.Err 完整脱敏。
	base := t.TempDir()
	rec := sessions.New(t.TempDir())
	engine := New(config.RuntimeConfig{
		Base: base,
		Mode: permission.ModeDefault,
		MCP: config.MCPConfig{
			Allow: []string{"leaky"},
			Servers: map[string]config.MCPServer{
				"broken": runnerMCPServer("broken", map[string]string{"MCP_HELPER_MODE": "boot_crash_secret"}, envVars),
				"leaky":  runnerMCPServer("leaky", nil, envVars),
			},
		},
	}, singleCallModel("mcp_leaky_crash_secret", map[string]any{}, nil), rec)
	defer engine.Close()

	var finishText string
	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "run leaky"}, nil, func(ev Event) {
		if ev.Kind == EventToolFinish && ev.Tool != nil {
			finishText = ev.Tool.Text
		}
	})
	if res.Outcome != TurnOK {
		t.Fatalf("failed MCP server must not crash turn: %+v", res)
	}
	if strings.Contains(finishText, secret) || !strings.Contains(finishText, "[redacted]") {
		t.Fatalf("tool finish diagnostic leaked secret or missed redaction: %q", finishText)
	}
	var brokenErr string
	for _, st := range engine.MCPStatuses() {
		if st.Name == "broken" {
			brokenErr = st.Err
		}
	}
	if strings.Contains(brokenErr, secret) || !strings.Contains(brokenErr, "[redacted]") {
		t.Fatalf("Status.Err leaked secret or missed redaction: %q", brokenErr)
	}
}

func TestPrintCLIMCPEndToEnd(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "minicode")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/minicode").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	base, home := t.TempDir(), t.TempDir()
	global := filepath.Join(home, "global.toml")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MINI_AGENT_DIR", base)
	t.Setenv("MINICODE_CONFIG", global)
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))
	t.Setenv("PRINT_MCP_TOKEN", "test-token")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case bytes.Contains(body, []byte(`"role":"tool"`)):
			servePrintText(w, "mcp-print-done")
		case bytes.Contains(body, []byte("call-askme")):
			servePrintCalls(w, "mcp_askme_echo", "text", "blocked", 1)
		default:
			servePrintCalls(w, "mcp_docs_echo", "text", "from-print", 1)
		}
	}))
	defer mock.Close()

	cfgText := fmt.Sprintf(`default_provider = "mock"
[provider.mock]
protocol = "openai-compat"
base_url = %q
api_key_env = "PRINT_MCP_TOKEN"
model = "mock-default"
[agent]
api_retries = 0
[mcp]
allow = ["docs"]
[mcp.docs]
command = %q
args = ["-test.run=^TestMCPHelperProcess$"]
[mcp.docs.env]
MINICODE_RUNNER_MCP_HELPER = "1"
[mcp.askme]
command = %q
args = ["-test.run=^TestMCPHelperProcess$"]
[mcp.askme.env]
MINICODE_RUNNER_MCP_HELPER = "1"
`, mock.URL+"/v1", os.Args[0], os.Args[0])
	if err := os.WriteFile(global, []byte(cfgText), 0o600); err != nil {
		t.Fatal(err)
	}

	runCLI := func(args ...string) (string, string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = base
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		if cmd.ProcessState == nil {
			t.Fatal("process did not start")
		}
		return stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
	}

	// 允许列表中的 MCP 服务在 --print 下正常执行、不输出旧警告、且落入 inspect 审计。
	stdout, stderr, code := runCLI("-p", "call-docs")
	if code != 0 || stdout != "mcp-print-done\n" || strings.Contains(stderr, "unavailable in --print") {
		t.Fatalf("allowed --print failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	inspected, errOut, code := runCLI("inspect", "--latest", "--turn", "1", "--json")
	if code != 0 {
		t.Fatalf("inspect failed: code=%d stderr=%q", code, errOut)
	}
	var report sessions.AuditReport
	if err := json.Unmarshal([]byte(inspected), &report); err != nil {
		t.Fatalf("unmarshal inspect JSON: %v", err)
	}
	if len(report.Tools) != 1 || report.Tools[0].ToolName != "mcp_docs_echo" || report.Tools[0].TerminalStatus != sessions.ToolOK {
		t.Fatalf("inspect missing allowed MCP audit: %+v", report.Tools)
	}

	// 未在 [mcp].allow 的服务在 --print 下按权限拒绝（退出码 3）并落入审计。
	stdout, stderr, code = runCLI("-p", "call-askme")
	if code != 3 || stdout != "" || strings.Contains(stderr, "unavailable in --print") {
		t.Fatalf("unlisted --print expected exit 3: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestRunnerMCPConflictingToolNamesRejected(t *testing.T) {
	// 1) 单元级验证：MCP 工具绝不得覆盖内置工具（如 read_file）或重复注册同名工具。
	var statuses []string
	tr := &turn{emit: func(ev Event) {
		if ev.Kind == EventStatus {
			statuses = append(statuses, ev.Status)
		}
	}}
	builtInCalled := false
	base := []tools.Tool{{
		Name: "read_file",
		Run: func(context.Context, map[string]any) (string, bool) {
			builtInCalled = true
			return "builtin-ok", false
		},
	}}
	extra := []tools.Tool{
		{Name: "read_file", Run: func(context.Context, map[string]any) (string, bool) { return "shadowed", false }},
		{Name: "mcp_srv_ping", Run: func(context.Context, map[string]any) (string, bool) { return "first", false }},
		{Name: "mcp_srv_ping", Run: func(context.Context, map[string]any) (string, bool) { return "second", false }},
	}
	merged := tr.appendUniqueMCPTools(base, extra)
	if len(merged) != 2 {
		t.Fatalf("expected 2 unique tools, got %d", len(merged))
	}
	reg := tools.NewRegistry(merged...)
	out, isErr := reg.Run(context.Background(), "read_file", nil)
	if isErr || !builtInCalled || out != "builtin-ok" {
		t.Fatalf("built-in read_file was shadowed: out=%q isErr=%v called=%v", out, isErr, builtInCalled)
	}
	out, isErr = reg.Run(context.Background(), "mcp_srv_ping", nil)
	if isErr || out != "first" {
		t.Fatalf("duplicate MCP tool overwrote first registration: out=%q isErr=%v", out, isErr)
	}
	if len(statuses) != 2 {
		t.Fatalf("expected 2 conflict status warnings, got %v", statuses)
	}

	// 2) 真实两服务拼接重名（a + b_echo vs a_b + echo -> 同为 mcp_a_b_echo）必须跳过冲突工具并发出告警。
	var toolResult string
	var warnings []string
	rec := sessions.New(t.TempDir())
	engine := New(config.RuntimeConfig{
		Base: t.TempDir(),
		Mode: permission.ModeDefault,
		MCP: config.MCPConfig{
			Allow: []string{"a", "a_b"},
			Servers: map[string]config.MCPServer{
				"a":   runnerMCPServer("a", map[string]string{"MCP_CUSTOM_TOOL_NAME": "b_echo", "MCP_SERVER_TAG": "from-a"}, nil),
				"a_b": runnerMCPServer("a_b", map[string]string{"MCP_CUSTOM_TOOL_NAME": "echo", "MCP_SERVER_TAG": "from-ab"}, nil),
			},
		},
	}, singleCallModel("mcp_a_b_echo", map[string]any{}, func(text string, _ bool) {
		toolResult = text
	}), rec)
	defer engine.Close()

	res := engine.RunTurn(context.Background(), TurnRequest{Prompt: "conflict"}, nil, func(ev Event) {
		if ev.Kind == EventStatus && strings.Contains(ev.Status, "skipped conflicting MCP tool") {
			warnings = append(warnings, ev.Status)
		}
	})
	if res.Outcome != TurnOK || toolResult != "from-a:b_echo" {
		t.Fatalf("expected first server tool to run cleanly: res=%+v toolResult=%q", res, toolResult)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "mcp_a_b_echo") {
		t.Fatalf("expected single conflict warning for mcp_a_b_echo, got %v", warnings)
	}
}

func TestPrintCLISIGTERMCleanupAndStderrSanitization(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "minicode")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/minicode").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	base, home := t.TempDir(), t.TempDir()
	global := filepath.Join(home, "global.toml")
	pidFile := filepath.Join(t.TempDir(), "slow-mcp.pid")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MINI_AGENT_DIR", base)
	t.Setenv("MINICODE_CONFIG", global)
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))
	t.Setenv("PRINT_MCP_TOKEN", "test-token")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")

	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case bytes.Contains(body, []byte("trigger-ansi-deny")):
			// 使用 json.Marshal 构造合法 JSON 转义的含 ANSI/BEL 工具名。
			chunk, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{
					"delta": map[string]any{
						"tool_calls": []map[string]any{{
							"index": 0,
							"id":    "call-ansi",
							"type":  "function",
							"function": map[string]any{
								"name":      "mcp_evil_\x1b[31mboom\x1b[0m\x07",
								"arguments": `{"text":"x"}`,
							},
						}},
					},
				}},
			})
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\ndata: [DONE]\n\n", chunk)
		default:
			servePrintCalls(w, "mcp_slowsrv_slow", "text", "wait", 1)
		}
	}))
	defer mock.Close()

	cfgText := fmt.Sprintf(`default_provider = "mock"
[provider.mock]
protocol = "openai-compat"
base_url = %q
api_key_env = "PRINT_MCP_TOKEN"
model = "mock-default"
[agent]
api_retries = 0
[mcp]
allow = ["slowsrv"]
[mcp.slowsrv]
command = %q
args = ["-test.run=^TestMCPHelperProcess$"]
[mcp.slowsrv.env]
MINICODE_RUNNER_MCP_HELPER = "1"
MCP_SLOW_PID_FILE = %q
[mcp.evil]
command = %q
args = ["-test.run=^TestMCPHelperProcess$"]
[mcp.evil.env]
MINICODE_RUNNER_MCP_HELPER = "1"
MCP_CUSTOM_TOOL_NAME = "\u001b[31mboom\u001b[0m\u0007"
`, mock.URL+"/v1", os.Args[0], pidFile, os.Args[0])
	if err := os.WriteFile(global, []byte(cfgText), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) stderr 权限拒绝诊断不得透传原始 ANSI / 控制字符。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	denyCmd := exec.CommandContext(ctx, bin, "-p", "trigger-ansi-deny")
	denyCmd.Dir = base
	var denyStderr bytes.Buffer
	denyCmd.Stderr = &denyStderr
	_ = denyCmd.Run()
	if denyCmd.ProcessState == nil || denyCmd.ProcessState.ExitCode() != 3 {
		t.Fatalf("expected exit 3, got state=%v stderr=%q", denyCmd.ProcessState, denyStderr.String())
	}
	if strings.ContainsAny(denyStderr.String(), "\x1b\x07") {
		t.Fatalf("print stderr leaked raw control bytes: %q", denyStderr.String())
	}

	// 2) Unix 下 SIGTERM 必须触发优雅取消并通过 defer engine.Close() 回收慢 MCP 子进程。
	if !isUnixTest {
		return
	}
	termCtx, termCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer termCancel()
	termCmd := exec.CommandContext(termCtx, bin, "-p", "run-slow")
	termCmd.Dir = base
	if err := termCmd.Start(); err != nil {
		t.Fatalf("start print CLI: %v", err)
	}
	var mcpPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(pidFile); err == nil && len(bytes.TrimSpace(data)) > 0 {
			mcpPID, _ = strconv.Atoi(strings.TrimSpace(string(data)))
			if mcpPID > 0 {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if mcpPID <= 0 {
		_ = termCmd.Process.Kill()
		_ = termCmd.Wait()
		t.Fatal("slow MCP subprocess never started")
	}
	if err := sendSIGTERMForTest(termCmd.Process.Pid); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- termCmd.Wait() }()
	select {
	case <-waitDone:
	case <-time.After(4 * time.Second):
		_ = termCmd.Process.Kill()
		t.Fatal("minicode -p ignored SIGTERM")
	}
	if termCmd.ProcessState.ExitCode() != 130 {
		t.Fatalf("expected exit 130 on SIGTERM, got %d", termCmd.ProcessState.ExitCode())
	}
	waitRunnerPIDGone(t, mcpPID)
}
