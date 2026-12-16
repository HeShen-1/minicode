package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
)

// 这两项测 CLI 到模型请求的装配,响应是本机模拟,不代表真实模型质量。
func cliCandidateScenarios() []scenario {
	return []scenario{
		{name: "cli_new_clears_history", run: cliEvalNew},
		{name: "cli_at_reference_lines", run: cliEvalAt},
	}
}

func cliEvalNew(ctx context.Context, _ llm.LanguageModel, base string) (scenarioResult, error) {
	model := &resetEvalModel{}
	rec := sessions.New(filepath.Join(base, "sessions"))
	defer rec.Close()
	e := runner.New(config.RuntimeConfig{Base: base, Mode: permission.ModeDefault}, model, rec)
	var approvals []permission.PromptRequest
	prompt := func(_ context.Context, req permission.PromptRequest) (permission.AskResponse, error) {
		approvals = append(approvals, req)
		decision := permission.OutcomeAllowSession
		if len(approvals) > 1 {
			decision = permission.OutcomeDeny
		}
		return permission.AskResponse{Decision: decision}, nil
	}
	first := e.RunTurn(ctx, runner.TurnRequest{Prompt: "OLD_DIALOG_CANARY"}, prompt, nil)
	second := e.RunTurn(ctx, runner.TurnRequest{Prompt: "SAME_SESSION_CANARY"}, prompt, nil)
	if first.Outcome != runner.TurnOK || second.Outcome != runner.TurnOK || len(approvals) != 1 {
		return scenarioResult{detail: "Session grant was not reused within its session"}, nil
	}
	e.Reset()
	var denied bool
	third := e.RunTurn(ctx, runner.TurnRequest{Prompt: "NEW_DIALOG_CANARY"}, prompt, func(ev runner.Event) {
		if ev.Kind == runner.EventToolFinish && ev.Tool.Status == sessions.ToolDenied {
			denied = true
		}
	})
	passed := third.Outcome == runner.TurnOK && len(approvals) == 2 && approvals[0].CanRemember && approvals[1].CanRemember &&
		approvals[0].SessionID == first.SessionID && approvals[1].SessionID == third.SessionID && first.SessionID != third.SessionID &&
		len(model.firstRequests) == 3 && strings.Contains(model.firstRequests[1], "OLD_DIALOG_CANARY") &&
		strings.Contains(model.firstRequests[2], "NEW_DIALOG_CANARY") && !strings.Contains(model.firstRequests[2], "OLD_DIALOG_CANARY") &&
		!strings.Contains(model.firstRequests[2], "SAME_SESSION_CANARY") && denied
	if !passed {
		return scenarioResult{detail: fmt.Sprintf("reset turn=%s, approvals=%+v, sessions=%q/%q, requests=%d, denied=%t",
			third.Outcome, approvals, first.SessionID, third.SessionID, len(model.firstRequests), denied)}, nil
	}
	return scenarioResult{passed: true}, nil
}

type resetEvalModel struct {
	llm.LanguageModel
	firstRequests []string
}

func (m *resetEvalModel) GenerateStream(_ context.Context, _ string, _ []llm.ToolInfo, msgs []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	last := msgs[len(msgs)-1].Blocks[0]
	return func(yield func(llm.StreamEvent) bool) {
		if last.Type == llm.BlockToolResult {
			if yield(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "OK"}) {
				yield(llm.StreamEvent{Kind: llm.EventDone, StopReason: "end_turn"})
			}
			return
		}
		history, _ := json.Marshal(msgs)
		m.firstRequests = append(m.firstRequests, string(history))
		// go test 属于需确认且可记忆的子命令。-help 只读取本地帮助。
		call := llm.ToolCall{ID: fmt.Sprintf("command-%d", len(m.firstRequests)), Name: "run_command", Input: map[string]any{"command": "go test -help"}}
		if yield(llm.StreamEvent{Kind: llm.EventToolCall, Call: call}) {
			yield(llm.StreamEvent{Kind: llm.EventDone, StopReason: "tool_use"})
		}
	}, nil
}

func cliEvalAt(ctx context.Context, _ llm.LanguageModel, base string) (scenarioResult, error) {
	exe, err := cliEvalExecutable(ctx, base)
	if err != nil {
		return scenarioResult{}, err
	}
	return cliEvalAtWithExe(ctx, exe, base)
}

func cliEvalExecutable(ctx context.Context, base string) (string, error) {
	exe, err := os.Executable()
	if err != nil || !strings.HasSuffix(exe, ".test") {
		return exe, err
	}
	// go test 的当前进程是测试二进制,不具备 minicode CLI;在隔离目录构建真实入口。
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("定位评测源码失败")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		// -trimpath 可让 runtime.Caller 返回相对路径;go test 的工作目录仍在模块内。
		root, err = os.Getwd()
		if err != nil {
			return "", err
		}
		for {
			if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
				break
			}
			parent := filepath.Dir(root)
			if parent == root {
				return "", fmt.Errorf("无法定位 minicode 模块根目录")
			}
			root = parent
		}
	}
	output := filepath.Join(base, "minicode-cli")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", output, "./cmd/minicode")
	cmd.Dir = root
	if data, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("构建评测 CLI: %w: %s", err, data)
	}
	return output, nil
}

func cliEvalAtWithExe(ctx context.Context, exe, base string) (scenarioResult, error) {
	// 钉住 @ 引用:只发送请求的行段,而不是整个文件。
	if err := os.WriteFile(filepath.Join(base, "ref.txt"), []byte("BEFORE_IGNORED\nSELECTED_VALUE\nAFTER_IGNORED\n"), 0o600); err != nil {
		return scenarioResult{}, err
	}
	requests, err := cliEvalSequence(ctx, exe, base, []cliEvalStep{{prompt: "请查看 @ref.txt:L2-L2"}})
	if err != nil {
		return scenarioResult{}, err
	}
	passed := len(requests) == 1 && strings.Contains(requests[0], "SELECTED_VALUE") &&
		!strings.Contains(requests[0], "BEFORE_IGNORED") && !strings.Contains(requests[0], "AFTER_IGNORED")
	return scenarioResult{passed: passed}, nil
}

type cliEvalStep struct {
	prompt string
	args   func(home string) ([]string, error)
}

func cliEvalSequence(ctx context.Context, exe, base string, steps []cliEvalStep) ([]string, error) {
	captures, err := cliEvalCaptureSequence(ctx, exe, base, steps)
	if err != nil {
		return nil, err
	}
	requests := make([]string, len(captures))
	for i, capture := range captures {
		requests[i] = capture.messages
	}
	return requests, nil
}

type cliEvalCapture struct {
	messages string
	system   string
}

func cliEvalCaptureSequence(ctx context.Context, exe, base string, steps []cliEvalStep) ([]cliEvalCapture, error) {
	// 只开放本地环回监听,子进程不继承宿主的任何密钥、代理和 provider URL。
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("启动本地模型模拟端点: %w", err)
	}
	var mu sync.Mutex
	var requests []cliEvalCapture
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var request struct {
			Messages json.RawMessage `json:"messages"`
			System   json.RawMessage `json:"system"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&request); err != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, cliEvalCapture{messages: string(request.Messages), system: string(request.System)})
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_eval\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"eval\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"+
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n"+
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}\n\n"+
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	})}
	go server.Serve(listener)
	defer server.Close()
	home := filepath.Join(base, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		return nil, err
	}
	for _, step := range steps {
		args := []string{"-p", step.prompt}
		if step.args != nil {
			extra, err := step.args(home)
			if err != nil {
				return nil, err
			}
			args = append(args, extra...)
		}
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = base
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "MINI_AGENT_DIR=" + base,
			"ANTHROPIC_BASE_URL=http://" + listener.Addr().String(), "ANTHROPIC_AUTH_TOKEN=eval-local-dummy",
			"MINI_AGENT_MODEL=eval-model", "NO_PROXY=127.0.0.1,localhost"}
		if output, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("评测 CLI 执行失败: %w: %s", err, output)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	return append([]cliEvalCapture(nil), requests...), nil
}
