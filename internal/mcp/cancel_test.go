package mcp

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/permission"
)

func TestMCPTrustAndPlan(t *testing.T) {
	fakeServer(t)
	m := NewManager(config.MCPConfig{Servers: map[string]config.MCPServer{"fake": {Name: "fake"}}})
	m.Discover()
	defer m.Stop("fake")
	gate := permission.NewGate(permission.ModeYolo, permission.Rules{AllowCommands: []string{"mcp:fake:echo"}}, nil, nil)
	tool := m.ToolDefs(gate)[0]
	if _, bad := tool.Run(t.Context(), nil); !bad {
		t.Fatal("untrusted server auto-allowed")
	}
	calls := 0
	gate.SetPromptV2(func(_ context.Context, p permission.PromptRequest) (permission.AskResponse, error) {
		calls++
		if p.CanRemember {
			t.Fatal("untrusted MCP grant")
		}
		return permission.AskResponse{Decision: permission.OutcomeAllowAlways}, nil
	})
	for range 2 {
		if out, bad := tool.Run(t.Context(), map[string]any{"text": "ok"}); bad || !strings.Contains(out, "echo:ok") {
			t.Fatal(out)
		}
	}
	gate.SetMode(permission.ModePlan)
	m.allow["fake"] = true
	if out, bad := tool.Run(t.Context(), nil); !bad || !strings.Contains(out, "plan") || calls != 2 {
		t.Fatal(out, calls)
	}
}

func TestMCPContextInterruptsPendingAndQueuedCalls(t *testing.T) {
	m := NewManager(config.MCPConfig{Servers: map[string]config.MCPServer{"s": {Name: "s"}}})
	s := m.servers["s"]
	reader, writer := io.Pipe()
	defer reader.Close()
	s.proc = process{stdin: writer, stop: func() { writer.Close() }}
	s.state = "ready"
	s.pending = map[int]chan rpcResponse{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, err := m.callTool(ctx, "s", "echo", nil); done <- err }()
	if _, err := bufio.NewReader(reader).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	queued, stop := context.WithCancel(t.Context())
	stop()
	if _, _, err := m.callTool(queued, "s", "echo", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || len(s.pending) != 0 || s.state != "stopped" {
			t.Fatal(err, s.state)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending MCP call ignored cancellation")
	}
}

func TestMinimalServerEnv(t *testing.T) {
	t.Setenv("PROVIDER_SECRET", "hidden")
	t.Setenv("LC_TEST", "kept")
	env, err := resolveEnv(config.MCPServer{Env: map[string]string{"EXPLICIT": "value"}})
	got := strings.Join(env, "\n")
	if err != nil || strings.Contains(got, "PROVIDER_SECRET=") || !strings.Contains(got, "LC_TEST=kept") || !strings.Contains(got, "EXPLICIT=value") {
		t.Fatal("wrong environment filtering", err)
	}
}
