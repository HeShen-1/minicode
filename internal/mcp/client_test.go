package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/permission"
)

// 假 server 的观测面(#57 评审修复回归):收到的 method 全序列(含通知)
// 与 spawn 次数;fakeServer 每次装假时清零,测试各自断言。
var (
	fakeMu      sync.Mutex
	fakeMethods []string
	fakeSpawns  atomic.Int32
)

// fakeServer 用 os.Pipe 模拟 stdio server,不依赖外部命令;每次 spawn 新建管道,
// 支持 Discover 停掉后首次调用重连。
func fakeServer(t *testing.T) {
	t.Helper()
	prev := spawnProcess
	fakeMu.Lock()
	fakeMethods = nil
	fakeMu.Unlock()
	fakeSpawns.Store(0)
	spawnProcess = func(config.MCPServer) (process, error) {
		fakeSpawns.Add(1)
		inR, inW, err := os.Pipe()
		if err != nil {
			return process{}, err
		}
		outR, outW, err := os.Pipe()
		if err != nil {
			return process{}, err
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer inR.Close()
			sc := bufio.NewScanner(inR)
			for sc.Scan() {
				var req struct {
					ID     *int           `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					continue
				}
				fakeMu.Lock()
				fakeMethods = append(fakeMethods, req.Method) // 通知也记:初始化次序回归要看它
				fakeMu.Unlock()
				if req.ID == nil {
					continue // 通知无响应
				}
				var result any
				switch req.Method {
				case "initialize":
					result = map[string]any{"protocolVersion": "2024-11-05"}
				case "tools/list":
					result = map[string]any{"tools": []any{map[string]any{
						"name": "echo", "description": "回显文本",
						"inputSchema": map[string]any{"type": "object",
							"properties": map[string]any{"text": map[string]any{"type": "string"}},
							"required":   []any{"text"}},
					}}}
				case "tools/call":
					name, _ := req.Params["name"].(string)
					args, _ := req.Params["arguments"].(map[string]any)
					text, _ := args["text"].(string)
					result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "echo:" + text + ":" + name}}}
				default:
					result = map[string]any{}
				}
				resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
				if _, err := fmt.Fprintln(outW, string(resp)); err != nil {
					return
				}
			}
		}()
		return process{stdin: inW, stdout: outR, stop: func() {
			inW.Close()
			outW.Close()
			<-done
		}}, nil
	}
	t.Cleanup(func() { spawnProcess = prev })
}

func TestManagerDiscoverToolsCallAndWhitelist(t *testing.T) {
	fakeServer(t)
	cfg := config.MCPConfig{
		Allow: []string{"fake"},
		Servers: map[string]config.MCPServer{
			"fake": {Name: "fake", Command: "noop", TimeoutMS: 3000},
		},
	}
	mgr := NewManager(cfg)
	mgr.Discover()

	defs := mgr.ToolDefs(permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil))
	if len(defs) != 1 || defs[0].Name != "mcp_fake_echo" {
		t.Fatalf("工具注册名/数量错误: %+v", defs)
	}
	if !strings.Contains(defs[0].Description, "回显文本") || len(defs[0].Required) != 1 {
		t.Fatalf("schema 未进工具清单: %+v", defs[0])
	}
	out, isErr := defs[0].Run(context.Background(), map[string]any{"text": "hi"})
	if isErr || !strings.Contains(out, "echo:hi:echo") {
		t.Fatalf("白名单调用失败: isErr=%v out=%q", isErr, out)
	}
}

func TestManagerDefaultAskDeniesWithoutAskFunc(t *testing.T) {
	fakeServer(t)
	cfg := config.MCPConfig{Servers: map[string]config.MCPServer{
		"fake": {Name: "fake", Command: "noop", TimeoutMS: 3000},
	}}
	mgr := NewManager(cfg)
	mgr.Discover()
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil) // 无问询端 = 拒绝
	defs := mgr.ToolDefs(gate)
	if len(defs) != 1 {
		t.Fatalf("want 1 tool, got %d", len(defs))
	}
	out, isErr := defs[0].Run(context.Background(), map[string]any{"text": "hi"})
	if !isErr || !strings.Contains(out, "未获批准") {
		t.Fatalf("默认应 Ask→fail-safe 拒绝: isErr=%v out=%q", isErr, out)
	}
}

// #57 评审修复回归:initialize 之后必须紧跟 notifications/initialized——
// Discover 抓完清单即停进程,惰性重连的 tools/call 也要成对发(严格实现的
// server 会拒收未初始化的请求)。
func TestEnsureSendsInitializedOnEveryConnection(t *testing.T) {
	fakeServer(t)
	mgr := NewManager(config.MCPConfig{Servers: map[string]config.MCPServer{
		"fake": {Name: "fake", Command: "noop", TimeoutMS: 3000},
	}})
	mgr.Discover() // 第一条连接:发现清单后即停
	if _, _, err := mgr.callTool(t.Context(), "fake", "echo", map[string]any{"text": "hi"}); err != nil {
		t.Fatalf("惰性重连后的调用失败: %v", err)
	}
	fakeMu.Lock()
	defer fakeMu.Unlock()
	sawInit := false
	for i, m := range fakeMethods {
		if m != "initialize" {
			continue
		}
		sawInit = true
		if i+1 >= len(fakeMethods) || fakeMethods[i+1] != "notifications/initialized" {
			t.Fatalf("第 %d 条 initialize 后未紧跟 initialized 通知: %v", i, fakeMethods)
		}
	}
	if !sawInit {
		t.Fatalf("假 server 未收到任何 initialize: %v", fakeMethods)
	}
}

// #57 评审修复回归:/mcp 预热(主 goroutine)与 agent 工具调用并发时,
// callMu 必须把 spawn 闸住——双 spawn 会重置 pending、孤儿化等待者并泄漏进程。
func TestConcurrentPreheatAndCallSingleSpawn(t *testing.T) {
	fakeServer(t)
	mgr := NewManager(config.MCPConfig{Servers: map[string]config.MCPServer{
		"fake": {Name: "fake", Command: "noop", TimeoutMS: 3000},
	}})
	mgr.Discover()
	fakeSpawns.Store(0) // 只统计重连路径的 spawn
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); mgr.Preheat("fake") }()
		go func() { defer wg.Done(); mgr.callTool(t.Context(), "fake", "echo", map[string]any{"text": "x"}) }()
	}
	wg.Wait()
	if n := fakeSpawns.Load(); n != 1 {
		t.Fatalf("并发预热+调用只允许 spawn 一次, got %d", n)
	}
}

// Discover 并行化的回归(评审 #57 修复):多 server 并行发现,工具清单各自
// 落位、互不串扰(-race 下验证并发安全);发现完即停进程的语义不变。
func TestDiscoverParallelServers(t *testing.T) {
	fakeServer(t)
	mgr := NewManager(config.MCPConfig{Servers: map[string]config.MCPServer{
		"a": {Name: "a", Command: "noop", TimeoutMS: 3000},
		"b": {Name: "b", Command: "noop", TimeoutMS: 3000},
		"c": {Name: "c", Command: "noop", TimeoutMS: 3000},
	}})
	mgr.Discover()
	st := mgr.Status()
	if len(st) != 3 {
		t.Fatalf("want 3 servers, got %d", len(st))
	}
	for _, s := range st {
		if len(s.Tools) != 1 || s.Tools[0].Name != "echo" {
			t.Fatalf("%s 清单串扰: %+v", s.Name, s.Tools)
		}
		if s.State != "idle" || !s.Discovered { // Discover 抓完清单即停进程(惰性调用)
			t.Fatalf("%s 发现后应停进程进入 idle: state=%s discovered=%v", s.Name, s.State, s.Discovered)
		}
	}
}
