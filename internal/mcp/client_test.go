package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/permission"
)

// fakeServer 用 os.Pipe 模拟 stdio server,不依赖外部命令;每次 spawn 新建管道,
// 支持 Discover 停掉后首次调用重连。
func fakeServer(t *testing.T) {
	t.Helper()
	prev := spawnProcess
	spawnProcess = func(config.MCPServer) (process, error) {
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
				if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
					continue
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
							"required": []any{"text"}},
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

	defs := mgr.ToolDefs(nil) // 白名单 server:不弹窗(nil gate 的审计是 no-op)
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
