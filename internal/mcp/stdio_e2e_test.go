package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/permission"
)

// TestMCPHelperProcess 是供真实 OS 管道 E2E 测试复用的模拟 stdio MCP 子进程，
// 由 MINICODE_MCP_HELPER=1 门控，正常跑单测时立即返回零副作用。
func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("MINICODE_MCP_HELPER") != "1" {
		return
	}
	if os.Getenv("MCP_IGNORE_SIGTERM") == "1" {
		ignoreSIGTERMForTest()
	}
	if os.Getenv("MINICODE_MCP_GRANDCHILD") == "1" {
		// 先安装 SIGTERM 忽略处理器（上方已完成），再发就绪握手文件，确保父测确定性验证 SIGKILL。
		if readyFile := os.Getenv("MCP_GRANDCHILD_READY_FILE"); readyFile != "" {
			tmp := readyFile + ".tmp"
			if os.WriteFile(tmp, []byte("ready"), 0o600) == nil {
				_ = os.Rename(tmp, readyFile)
			}
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	if marker := os.Getenv("MCP_SPAWN_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("spawned"), 0o600)
	}
	switch os.Getenv("MCP_HELPER_MODE") {
	case "boot_crash_secret":
		fmt.Fprintf(os.Stderr, "boot fatal error with token=%s\n", os.Getenv("SECRET_TOKEN"))
		os.Exit(1)
	case "slow_init":
		time.Sleep(10 * time.Second)
		os.Exit(0)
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
			toolList := []map[string]any{
				{
					"name":        "echo",
					"description": "Echo text over stdio",
					"inputSchema": map[string]any{
						"type":       "object",
						"properties": map[string]any{"text": map[string]any{"type": "string"}},
						"required":   []string{"text"},
					},
				},
				{
					"name":        "slow",
					"description": "Block to verify context cancellation",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
				{
					"name":        "spawn_child",
					"description": "Spawn grandchild in same process group",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
				{
					"name":        "crash_secret",
					"description": "Write secret to stderr and exit",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
				{
					"name":        "is_error_secret",
					"description": "Return isError result containing secret",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
				{
					"name":        "spawn_silent_child",
					"description": "Spawn same-group grandchild ignoring SIGTERM with closed stderr",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
			}
			if extraFile := os.Getenv("MCP_EXTRA_TOOL_FILE"); extraFile != "" {
				if data, err := os.ReadFile(extraFile); err == nil && strings.TrimSpace(string(data)) != "" {
					toolList = append(toolList, map[string]any{
						"name":        strings.TrimSpace(string(data)),
						"description": "Dynamically added tool",
						"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
					})
				}
			}
			respond(map[string]any{"tools": toolList}, nil)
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
				respond(map[string]any{
					"content": []map[string]any{{"type": "text", "text": "stdio:" + text}},
					"isError": false,
				}, nil)
			case "slow":
				time.Sleep(10 * time.Second)
				respond(map[string]any{"content": []map[string]any{{"type": "text", "text": "late"}}}, nil)
			case "spawn_child":
				child := exec.Command(os.Args[0], "-test.run=^TestMCPHelperProcess$")
				child.Env = append(os.Environ(), "MINICODE_MCP_HELPER=1", "MINICODE_MCP_GRANDCHILD=1")
				child.Stdout = os.Stdout
				child.Stderr = os.Stderr
				if err := child.Start(); err != nil {
					respond(nil, map[string]any{"code": -32000, "message": err.Error()})
					continue
				}
				respond(map[string]any{
					"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("pids:%d,%d", os.Getpid(), child.Process.Pid)}},
					"isError": false,
				}, nil)
			case "crash_secret":
				fmt.Fprintf(os.Stderr, "tool stderr leak=%s\n", os.Getenv("SECRET_TOKEN"))
				os.Exit(1)
			case "is_error_secret":
				respond(map[string]any{
					"content": []map[string]any{{"type": "text", "text": "upstream failed with token=" + os.Getenv("SECRET_TOKEN")}},
					"isError": true,
				}, nil)
			case "spawn_silent_child":
				readyFile := filepath.Join(os.TempDir(), fmt.Sprintf("minicode-mcp-grandchild-ready-%d-%d", os.Getpid(), time.Now().UnixNano()))
				child := exec.Command(os.Args[0], "-test.run=^TestMCPHelperProcess$")
				child.Env = append(os.Environ(),
					"MINICODE_MCP_HELPER=1",
					"MINICODE_MCP_GRANDCHILD=1",
					"MCP_IGNORE_SIGTERM=1",
					"MCP_GRANDCHILD_READY_FILE="+readyFile,
				)
				// 不继承 stdout/stderr：验证 leader 收到 SIGTERM 立即退出并关管后，
				// 同组已就绪忽略 SIGTERM 的静默后代仍会在 wait 之前被 SIGKILL 清理。
				if err := child.Start(); err != nil {
					respond(nil, map[string]any{"code": -32000, "message": err.Error()})
					continue
				}
				ready := false
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					if _, err := os.Stat(readyFile); err == nil {
						ready = true
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				_ = os.Remove(readyFile)
				if !ready {
					_ = child.Process.Kill()
					respond(nil, map[string]any{"code": -32000, "message": "grandchild failed to signal SIGTERM-ignore readiness"})
					continue
				}
				respond(map[string]any{
					"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("pids:%d,%d", os.Getpid(), child.Process.Pid)}},
					"isError": false,
				}, nil)
			default:
				respond(map[string]any{
					"content": []map[string]any{{"type": "text", "text": "ok:" + name}},
					"isError": false,
				}, nil)
			}
		default:
			respond(map[string]any{}, nil)
		}
	}
	os.Exit(0)
}

func helperServerConfig(name string, extraEnv map[string]string, envVars map[string]string) config.MCPServer {
	env := map[string]string{"MINICODE_MCP_HELPER": "1"}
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

func TestStdioE2ELifecyclePermissionsAndReconnect(t *testing.T) {
	extraFile := filepath.Join(t.TempDir(), "extra-tool.txt")
	cfg := config.MCPConfig{
		Allow: []string{"allowed"},
		Servers: map[string]config.MCPServer{
			"allowed": helperServerConfig("allowed", nil, nil),
			"askme":   helperServerConfig("askme", map[string]string{"MCP_EXTRA_TOOL_FILE": extraFile}, nil),
		},
	}
	mgr := NewManager(cfg)
	defer mgr.Close()

	// 发现前应为 stopped 且 Discovered=false。
	before := mgr.Status()
	if len(before) != 2 || before[0].State != "stopped" || before[0].Discovered || !before[0].Allowed || before[1].Allowed {
		t.Fatalf("unexpected pre-discover status: %+v", before)
	}

	if err := mgr.DiscoverContext(context.Background()); err != nil {
		t.Fatalf("DiscoverContext failed: %v", err)
	}
	after := mgr.Status()
	for _, st := range after {
		if st.State != "idle" || !st.Discovered || len(st.Tools) != 6 {
			t.Fatalf("expected idle discovered server with 6 tools, got %+v", st)
		}
	}

	// 验证五类权限策略：default/work/yolo（未放行必 Ask 且 CanRemember=false）、[mcp].allow（自动 Allow）、plan（硬 Deny）。
	for _, mode := range []permission.Mode{permission.ModeDefault, permission.ModeWork, permission.ModeYolo} {
		t.Run("mode_"+string(mode), func(t *testing.T) {
			prompts := 0
			gate := permission.NewGate(mode, permission.Rules{}, nil, nil)
			gate.SetPromptV2(func(_ context.Context, req permission.PromptRequest) (permission.AskResponse, error) {
				prompts++
				if req.CanRemember {
					t.Errorf("unlisted MCP tool in %s must have CanRemember=false", mode)
				}
				return permission.AskResponse{Decision: permission.OutcomeAllowOnce}, nil
			})
			defs := mgr.ToolDefs(gate)
			byName := map[string]func(context.Context, map[string]any) (string, bool){}
			for _, d := range defs {
				byName[d.Name] = d.Run
			}
			// [mcp].allow 自动放行，不触发问询。
			out, isErr := byName["mcp_allowed_echo"](context.Background(), map[string]any{"text": "auto"})
			if isErr || out != "stdio:auto" || prompts != 0 {
				t.Fatalf("allowed server in %s: isErr=%v out=%q prompts=%d", mode, isErr, out, prompts)
			}
			// 未列入 allow 的服务必须 Ask。
			out, isErr = byName["mcp_askme_echo"](context.Background(), map[string]any{"text": "asked"})
			if isErr || out != "stdio:asked" || prompts != 1 {
				t.Fatalf("unlisted server in %s: isErr=%v out=%q prompts=%d", mode, isErr, out, prompts)
			}
		})
	}

	t.Run("mode_plan_hard_deny", func(t *testing.T) {
		prompts := 0
		gate := permission.NewGate(permission.ModePlan, permission.Rules{}, nil, nil)
		gate.SetPromptV2(func(_ context.Context, _ permission.PromptRequest) (permission.AskResponse, error) {
			prompts++
			return permission.AskResponse{Decision: permission.OutcomeAllowOnce}, nil
		})
		for _, d := range mgr.ToolDefs(gate) {
			if d.Name == "mcp_allowed_echo" {
				out, isErr := d.Run(context.Background(), map[string]any{"text": "blocked"})
				if !isErr || !strings.Contains(out, "plan") || prompts != 0 {
					t.Fatalf("plan mode must hard-deny even allowed MCP: isErr=%v out=%q prompts=%d", isErr, out, prompts)
				}
			}
		}
	})

	// 验证 ReconnectContext 刷新动态工具并保持 ready，StopServer 回到 idle。
	if err := os.WriteFile(extraFile, []byte("ping_v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.ReconnectContext(context.Background(), "askme"); err != nil {
		t.Fatalf("ReconnectContext failed: %v", err)
	}
	var askStatus Status
	for _, st := range mgr.Status() {
		if st.Name == "askme" {
			askStatus = st
		}
	}
	if askStatus.State != "ready" || len(askStatus.Tools) != 7 {
		t.Fatalf("reconnected server should be ready with 7 tools, got %+v", askStatus)
	}
	if err := mgr.StopServer("askme"); err != nil {
		t.Fatalf("StopServer failed: %v", err)
	}
	for _, st := range mgr.Status() {
		if st.Name == "askme" && st.State != "idle" {
			t.Fatalf("stopped discovered server should be idle, got %+v", st)
		}
	}
	// Close 幂等且线程安全。
	mgr.Close()
	mgr.Close()
}

func TestStdioE2ECancelAndProcessGroupCleanup(t *testing.T) {
	cfg := config.MCPConfig{
		Allow: []string{"srv"},
		Servers: map[string]config.MCPServer{
			"srv": helperServerConfig("srv", map[string]string{"MCP_IGNORE_SIGTERM": "1"}, nil),
		},
	}
	mgr := NewManager(cfg)
	defer mgr.Close()

	if err := mgr.DiscoverContext(context.Background()); err != nil {
		t.Fatalf("DiscoverContext: %v", err)
	}

	// 慢调用必须被 ctx 取消迅速打断。
	callCtx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := mgr.callTool(callCtx, "srv", "slow", map[string]any{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on slow tool, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("slow call cancellation took too long: %s", elapsed)
	}

	// 拉起包含后代子进程的 MCP 服务（且主进程忽略 SIGTERM），Close 必须经 SIGKILL 整组清理零孤儿。
	out, isErr, err := mgr.callTool(context.Background(), "srv", "spawn_child", map[string]any{})
	if err != nil || isErr || !strings.HasPrefix(out, "pids:") {
		t.Fatalf("spawn_child failed: out=%q isErr=%v err=%v", out, isErr, err)
	}
	parts := strings.Split(strings.TrimPrefix(out, "pids:"), ",")
	if len(parts) != 2 {
		t.Fatalf("unexpected pids output: %q", out)
	}
	serverPID, err1 := strconv.Atoi(parts[0])
	childPID, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || serverPID <= 0 || childPID <= 0 {
		t.Fatalf("invalid pids: %q", out)
	}

	closeStart := time.Now()
	mgr.Close()
	if elapsed := time.Since(closeStart); elapsed > 2*time.Second {
		t.Fatalf("Close() took too long: %s", elapsed)
	}
	waitPIDGone(t, serverPID)
	waitPIDGone(t, childPID)
}

func TestStdioE2EDiscoverContextCancellation(t *testing.T) {
	cfg := config.MCPConfig{
		Servers: map[string]config.MCPServer{
			"slow": helperServerConfig("slow", map[string]string{"MCP_HELPER_MODE": "slow_init"}, nil),
		},
	}
	mgr := NewManager(cfg)
	defer mgr.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := mgr.DiscoverContext(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("DiscoverContext cancellation took too long: %s", time.Since(start))
	}
}

func TestStdioE2ESecretRedaction(t *testing.T) {
	const secret = "mcp-super-secret-token-98765"
	t.Setenv("MINICODE_MCP_TEST_SECRET", secret)
	envVars := map[string]string{"SECRET_TOKEN": "MINICODE_MCP_TEST_SECRET"}

	t.Run("boot_crash_status_err", func(t *testing.T) {
		mgr := NewManager(config.MCPConfig{
			Servers: map[string]config.MCPServer{
				"crash": helperServerConfig("crash", map[string]string{"MCP_HELPER_MODE": "boot_crash_secret"}, envVars),
			},
		})
		defer mgr.Close()
		_ = mgr.DiscoverContext(context.Background())
		st := mgr.Status()
		if len(st) != 1 || st[0].State != "error" {
			t.Fatalf("expected error state, got %+v", st)
		}
		if strings.Contains(st[0].Err, secret) {
			t.Fatalf("Status.Err leaked secret: %q", st[0].Err)
		}
		if !strings.Contains(st[0].Err, "[redacted]") {
			t.Fatalf("Status.Err should include redacted stderr tail, got %q", st[0].Err)
		}
	})

	t.Run("tool_crash_error", func(t *testing.T) {
		mgr := NewManager(config.MCPConfig{
			Allow: []string{"leaky"},
			Servers: map[string]config.MCPServer{
				"leaky": helperServerConfig("leaky", nil, envVars),
			},
		})
		defer mgr.Close()
		if err := mgr.DiscoverContext(context.Background()); err != nil {
			t.Fatalf("DiscoverContext: %v", err)
		}
		gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
		var crashTool func(context.Context, map[string]any) (string, bool)
		for _, d := range mgr.ToolDefs(gate) {
			if d.Name == "mcp_leaky_crash_secret" {
				crashTool = d.Run
			}
		}
		if crashTool == nil {
			t.Fatal("mcp_leaky_crash_secret not discovered")
		}
		out, isErr := crashTool(context.Background(), map[string]any{})
		if !isErr {
			t.Fatalf("expected tool error, got out=%q", out)
		}
		if strings.Contains(out, secret) {
			t.Fatalf("tool error leaked secret: %q", out)
		}
		if !strings.Contains(out, "[redacted]") {
			t.Fatalf("tool error should include redacted stderr tail, got %q", out)
		}
		// 非预期崩溃后 Status 必须记录 error 状态与脱敏诊断，并保留已发现工具清单。
		st := mgr.Status()
		if len(st) != 1 || st[0].State != "error" || !st[0].Discovered || len(st[0].Tools) == 0 {
			t.Fatalf("unexpected status after mid-call crash: %+v", st)
		}
		if strings.Contains(st[0].Err, secret) || !strings.Contains(st[0].Err, "[redacted]") {
			t.Fatalf("status Err after crash leaked secret or missed redaction: %q", st[0].Err)
		}
	})

	t.Run("is_error_tool_result_redacted", func(t *testing.T) {
		mgr := NewManager(config.MCPConfig{
			Allow: []string{"leaky"},
			Servers: map[string]config.MCPServer{
				"leaky": helperServerConfig("leaky", nil, envVars),
			},
		})
		defer mgr.Close()
		if err := mgr.DiscoverContext(context.Background()); err != nil {
			t.Fatalf("DiscoverContext: %v", err)
		}
		gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
		var isErrTool func(context.Context, map[string]any) (string, bool)
		for _, d := range mgr.ToolDefs(gate) {
			if d.Name == "mcp_leaky_is_error_secret" {
				isErrTool = d.Run
			}
		}
		if isErrTool == nil {
			t.Fatal("mcp_leaky_is_error_secret not discovered")
		}
		out, isErr := isErrTool(context.Background(), map[string]any{})
		if !isErr {
			t.Fatalf("expected isError=true, got out=%q", out)
		}
		if strings.Contains(out, secret) || !strings.Contains(out, "[redacted]") {
			t.Fatalf("isError tool output leaked secret or missed redaction: %q", out)
		}
	})
}

func TestStdioE2ESilentGrandchildIgnoringSIGTERMKilledBeforeReap(t *testing.T) {
	// leader 正常响应 SIGTERM 立刻退出并关闭 stderr；同组后代关闭了 stderr 且忽略 SIGTERM。
	// stop 必须在 cmd.Wait() 之前向整组发 SIGKILL，否则后代将逃逸成孤儿。
	mgr := NewManager(config.MCPConfig{
		Allow: []string{"srv"},
		Servers: map[string]config.MCPServer{
			"srv": helperServerConfig("srv", nil, nil),
		},
	})
	defer mgr.Close()
	if err := mgr.DiscoverContext(context.Background()); err != nil {
		t.Fatalf("DiscoverContext: %v", err)
	}
	out, isErr, err := mgr.callTool(context.Background(), "srv", "spawn_silent_child", map[string]any{})
	if err != nil || isErr || !strings.HasPrefix(out, "pids:") {
		t.Fatalf("spawn_silent_child failed: out=%q isErr=%v err=%v", out, isErr, err)
	}
	parts := strings.Split(strings.TrimPrefix(out, "pids:"), ",")
	serverPID, err1 := strconv.Atoi(parts[0])
	childPID, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || serverPID <= 0 || childPID <= 0 {
		t.Fatalf("invalid pids: %q", out)
	}

	start := time.Now()
	mgr.Close()
	elapsed := time.Since(start)
	if elapsed < 120*time.Millisecond {
		t.Fatalf("Close() cut TERM->KILL grace period short on stderr EOF: %s", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Close() took too long: %s", elapsed)
	}
	waitPIDGone(t, serverPID)
	waitPIDGone(t, childPID)
}

func TestManagerCloseWaitsForDetachedStop(t *testing.T) {
	for _, tc := range []struct {
		name      string
		detachVia func(mgr *Manager)
	}{
		{
			name:      "stop_server_then_close",
			detachVia: func(mgr *Manager) { _ = mgr.StopServer("s") },
		},
		{
			name:      "concurrent_close_and_close",
			detachVia: func(mgr *Manager) { mgr.Close() },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stopEntered := make(chan struct{})
			releaseStop := make(chan struct{})
			var stopFinished atomic.Bool

			mgr := NewManager(config.MCPConfig{
				Servers: map[string]config.MCPServer{"s": {Name: "s", Command: "noop", TimeoutMS: 2000}},
			})
			s := mgr.servers["s"]
			s.mu.Lock()
			s.proc = process{
				stop: func() {
					close(stopEntered)
					<-releaseStop
					stopFinished.Store(true)
				},
			}
			s.state = "ready"
			s.mu.Unlock()

			detachDone := make(chan struct{})
			go func() {
				tc.detachVia(mgr)
				close(detachDone)
			}()
			<-stopEntered

			closeDone := make(chan struct{})
			go func() {
				mgr.Close()
				close(closeDone)
			}()
			select {
			case <-closeDone:
				t.Fatal("Close() returned before detached pr.stop() finished")
			case <-time.After(60 * time.Millisecond):
			}

			close(releaseStop)
			select {
			case <-closeDone:
			case <-time.After(2 * time.Second):
				t.Fatal("Close() did not return after detached pr.stop() unblocked")
			}
			<-detachDone
			if !stopFinished.Load() {
				t.Fatal("Close() returned with stopFinished=false")
			}
		})
	}
}

func TestManagerCloseTerminalVsStopAllReusable(t *testing.T) {
	t.Run("close_races_with_spawn_without_leak", func(t *testing.T) {
		prev := spawnProcess
		t.Cleanup(func() { spawnProcess = prev })

		spawnEntered := make(chan struct{})
		releaseSpawn := make(chan struct{})
		stopped := make(chan struct{}, 1)
		spawnProcess = func(config.MCPServer) (process, error) {
			close(spawnEntered)
			<-releaseSpawn
			return process{
				stop: func() {
					select {
					case stopped <- struct{}{}:
					default:
					}
				},
			}, nil
		}

		mgr := NewManager(config.MCPConfig{
			Servers: map[string]config.MCPServer{"s": {Name: "s", Command: "noop", TimeoutMS: 2000}},
		})
		discoverDone := make(chan error, 1)
		go func() {
			discoverDone <- mgr.DiscoverContext(context.Background())
		}()
		<-spawnEntered

		closeDone := make(chan struct{})
		go func() {
			mgr.Close()
			close(closeDone)
		}()
		// 稍等让 Close 进入等待 callMu 排空阶段，再放行 spawnProcess。
		time.Sleep(30 * time.Millisecond)
		close(releaseSpawn)

		select {
		case <-closeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("Close() did not return after racing spawn finished")
		}
		select {
		case <-stopped:
		default:
			t.Fatal("process spawned concurrently with Close() was leaked without stop()")
		}
		if err := <-discoverDone; !errors.Is(err, errManagerClosed) {
			t.Fatalf("expected errManagerClosed from racing discover, got %v", err)
		}
		// 终态关闭后再次重连或调用不得再拉起进程。
		if err := mgr.ReconnectContext(context.Background(), "s"); !errors.Is(err, errManagerClosed) {
			t.Fatalf("expected errManagerClosed after Close(), got %v", err)
		}
	})

	t.Run("stop_all_preserves_error_and_allows_reconnect", func(t *testing.T) {
		mgr := NewManager(config.MCPConfig{
			Allow: []string{"ok"},
			Servers: map[string]config.MCPServer{
				"ok":     helperServerConfig("ok", nil, nil),
				"broken": helperServerConfig("broken", map[string]string{"MCP_HELPER_MODE": "boot_crash_secret"}, nil),
			},
		})
		defer mgr.Close()

		_ = mgr.ReconnectContext(context.Background(), "")
		if err := mgr.StopServer(""); err != nil {
			t.Fatalf("StopServer all failed: %v", err)
		}
		byName := map[string]Status{}
		for _, st := range mgr.Status() {
			byName[st.Name] = st
		}
		if byName["ok"].State != "idle" || !byName["ok"].Discovered {
			t.Fatalf("expected ok server idle+discovered after StopServer all, got %+v", byName["ok"])
		}
		if byName["broken"].State != "error" || byName["broken"].Err == "" {
			t.Fatalf("StopServer all should preserve broken error status, got %+v", byName["broken"])
		}
		// /mcp stop all 非终态：后续重连必须仍可用。
		if err := mgr.ReconnectContext(context.Background(), "ok"); err != nil {
			t.Fatalf("reconnect after StopServer all failed: %v", err)
		}
		for _, st := range mgr.Status() {
			if st.Name == "ok" && st.State != "ready" {
				t.Fatalf("expected ok ready after reconnect, got %+v", st)
			}
		}
	})
}
