package runner

import (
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
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/sessions"
)

func TestPrintInspectCLI(t *testing.T) {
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
	t.Setenv("PRINT_TEST_TOKEN", "test-secret-header")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	for name, value := range map[string]string{"sample.txt": "worktree test content\n", "AGENTS.md": "Test project instructions.\n"} {
		if err := os.WriteFile(filepath.Join(base, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	var captured [][]byte
	blocking := make(chan struct{}, 2)
	var mock = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-secret-header" || r.URL.Path != "/private-path/chat/completions" {
			t.Errorf("unexpected request route or missing mock authentication: %s", r.URL.Path)
		}
		mu.Lock()
		captured = append(captured, body)
		mu.Unlock()
		switch {
		case bytes.Contains(body, []byte("trigger-timeout")):
			blocking <- struct{}{}
			<-r.Context().Done()
		case bytes.Contains(body, []byte("trigger-error")):
			http.Error(w, "mock model error", 401)
		case bytes.Contains(body, []byte(`"role":"tool"`)):
			servePrintText(w, "final answer")
		case bytes.Contains(body, []byte("trigger-deny")) || bytes.Contains(body, []byte("trigger-budget")):
			servePrintCalls(w, "run_command", "command", "touch executed.txt", 1)
		case bytes.Contains(body, []byte("trigger-ceiling")):
			servePrintCalls(w, "run_command", "command", "cat sample.txt", 1)
		case bytes.Contains(body, []byte("line one")):
			servePrintCalls(w, "read_file", "path", "sample.txt", 2)
		default:
			servePrintText(w, "single answer")
		}
	}))
	defer mock.Close()
	if err := os.WriteFile(global, []byte(fmt.Sprintf(`private_capture = true
default_provider = "mock"
[provider.mock]
protocol = "openai-compat"
base_url = %q
api_key_env = "PRINT_TEST_TOKEN"
model = "mock-default"
[agent]
api_retries = 0
`, mock.URL+"/private-path")), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(stdin string, args ...string) (string, string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir, cmd.Stdin = base, strings.NewReader(stdin)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if cmd.ProcessState == nil {
			t.Fatalf("start CLI: %v", err)
		}
		return stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
	}

	stdout, stderr, code := run("line one\nline two\n", "--model", "cli-model", "--print", "-")
	if code != 0 || stdout != "final answer\n" || stderr != "" {
		t.Fatalf("print=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	export := filepath.Join(home, "export.json")
	inspected, stderr, code := run("", "inspect", "--latest", "--turn", "1", "--json", "--export", export)
	if code != 0 {
		t.Fatalf("inspect=%d: %s", code, stderr)
	}
	var report sessions.AuditReport
	if err := json.Unmarshal([]byte(inspected), &report); err != nil {
		t.Fatalf("inspect JSON: %v: %s", err, inspected)
	}
	if len(report.Requests) != 2 || len(report.Tools) != 2 || len(report.Usage) != 2 {
		t.Fatalf("expected two requests, tools and usage entries: %s", inspected)
	}
	r := report.Requests[0]
	if r.Model != "cli-model" || r.RedactedEndpoint != mock.URL || r.CaptureMode != sessions.CaptureSent ||
		!reflect.DeepEqual(r.MessageOrder, []string{"system", "user"}) || len(r.ToolSchemaNames) != 9 ||
		len(r.InstructionSources) != 1 || filepath.Base(r.InstructionSources[0]) != "AGENTS.md" {
		t.Fatalf("wrong initial request audit: %+v", r)
	}
	mu.Lock()
	firstRequest, secondRequest := captured[0], captured[1]
	mu.Unlock()
	if !bytes.Contains(firstRequest, []byte(`line one\nline two\n`)) ||
		bytes.Count(secondRequest, []byte("worktree test content")) != 2 ||
		!reflect.DeepEqual(report.Requests[1].MessageOrder, []string{"system", "user", "assistant", "tool", "tool"}) {
		t.Fatalf("request body did not preserve the input or both tool results: %s", secondRequest)
	}
	var body struct {
		Tools    []json.RawMessage
		Messages []struct{ Content json.RawMessage }
	}
	if err := json.Unmarshal(firstRequest, &body); err != nil {
		t.Fatal(err)
	}
	schemas, err := json.Marshal(body.Tools)
	if err != nil {
		t.Fatal(err)
	}
	var system string
	if err := json.Unmarshal(body.Messages[0].Content, &system); err != nil {
		t.Fatal(err)
	}
	if r.SystemPromptDigest != digest([]byte(system)) || r.SystemPromptBytes != len(system) ||
		r.ToolSchemaDigest != digest(schemas) {
		t.Fatalf("audit fingerprints disagree with captured wire JSON: %+v", r)
	}
	seen := map[string]bool{}
	for _, tool := range report.Tools {
		seen[tool.CallID] = true
		if tool.ModelTurn != 1 || tool.Attempt != 1 || tool.TerminalStatus != sessions.ToolOK || tool.StartedAt == nil ||
			tool.FinishedAt.Before(*tool.StartedAt) || tool.TruncatedBytes == 0 || tool.RedactedArgs["path"] != "[redacted]" {
			t.Errorf("incorrect parallel tool audit: %+v", tool)
		}
	}
	if !seen["call-0"] || !seen["call-1"] || *report.Usage[1].Input != 30 || *report.Usage[1].CacheRead != 10 ||
		report.Usage[1].CallKind != sessions.UsageMain || report.Usage[1].Cost.Status != sessions.CostUnknown {
		t.Fatalf("missing tool identity or wrong usage accounting: %+v", report)
	}
	files, _ := filepath.Glob(filepath.Join(home, ".minicode", "sessions", "*", r.PrivateCaptureRef))
	if len(files) != 1 {
		t.Fatalf("private request file missing: %q", r.PrivateCaptureRef)
	}
	payload, err := os.ReadFile(files[0])
	if err != nil || !bytes.Equal(payload, firstRequest) || bytes.Contains(payload, []byte("test-secret-header")) {
		t.Fatalf("private capture differs from request body or contains auth: %v", err)
	}
	redacted, err := os.ReadFile(export)
	if err != nil || strings.Contains(string(redacted), home) || strings.Contains(string(redacted), "private_capture_ref") ||
		strings.Contains(string(redacted), r.PrivateCaptureRef) || strings.Contains(string(redacted), "worktree test content") ||
		strings.Contains(string(redacted), "private-path") {
		t.Fatalf("export leaked metadata or content: %s, %v", redacted, err)
	}
	for _, path := range []string{export, files[0]} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("expected private file %s: %v (%v)", path, info, err)
		}
	}
	human, stderr, code := run("", "inspect", report.SessionID)
	if code != 0 || stderr != "" || !strings.Contains(human, "2 requests · 0 compactions · 2 tools") ||
		!strings.Contains(human, "Input includes cache") || !strings.Contains(human, "cost=unknown") ||
		!strings.Contains(human, r.PrivateCaptureRef) || strings.Contains(human, "worktree test content") {
		t.Fatalf("human inspect: %d %q %q", code, human, stderr)
	}

	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"permission", []string{"-p", "trigger-deny"}, 3},
		{"turn limit", []string{"-p", "trigger-budget", "--max-turns", "1", "--no-session"}, 4},
		{"timeout", []string{"-p", "trigger-timeout", "--timeout", "700ms", "--no-session"}, 4},
		{"model error", []string{"-p", "trigger-error", "--no-session"}, 1},
		{"duplicate prompts", []string{"-p", "a", "--print", "b"}, 2},
		{"positional prompt", []string{"-p", "a", "b"}, 2},
		{"resume conflict", []string{"-p", "a", "--resume", "old"}, 2},
		{"bad duration", []string{"-p", "a", "--timeout", "fortnight"}, 2},
		{"inspect conflict", []string{"inspect", "--latest", report.SessionID}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := run("", tc.args...)
			if code != tc.code || stdout != "" || stderr == "" {
				t.Fatalf("expected exit %d and diagnostic, got %d stdout=%q stderr=%q", tc.code, code, stdout, stderr)
			}
		})
	}

	if runtime.GOOS != "windows" {
		<-blocking // The timeout case above has already reached the server.
		t.Run("interrupt", func(t *testing.T) {
			cmd := exec.Command(bin, "-p", "trigger-timeout", "--no-session")
			cmd.Dir = base
			var out, diag bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &diag
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			select {
			case <-blocking:
			case <-time.After(5 * time.Second):
				t.Fatal("interrupted prompt never reached local HTTP server")
			}
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			waited := make(chan error, 1)
			go func() { waited <- cmd.Wait() }()
			select {
			case <-waited:
			case <-time.After(5 * time.Second):
				t.Fatal("cancelled CLI did not exit")
			}
			if code := cmd.ProcessState.ExitCode(); code != 130 || out.Len() != 0 || !strings.Contains(diag.String(), "canceled") {
				t.Fatalf("SIGINT: code=%d stdout=%q stderr=%q", code, out.String(), diag.String())
			}
		})
	}

	if err := os.WriteFile(filepath.Join(base, ".minicode.toml"), []byte("[permissions]\nmode = 'plan'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stdout, stderr, code := run("", "-p", "trigger-ceiling"); code != 3 || stdout != "" || !strings.Contains(stderr, "permission denied") {
		t.Fatalf("untrusted plan auto-approved a command: %d %q %q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(base, "executed.txt")); !os.IsNotExist(err) {
		t.Fatalf("denied shell was executed: %v", err)
	}
	all, _ := filepath.Glob(filepath.Join(home, ".minicode", "sessions", "*", "*.jsonl"))
	if len(all) != 3 {
		t.Fatalf("--no-session wrote an unexpected session: %v", all)
	}
}

func servePrintCalls(w http.ResponseWriter, tool, key, value string, n int) {
	w.Header().Set("Content-Type", "text/event-stream")
	for i := range n {
		argument, _ := json.Marshal(map[string]string{key: value})
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":%d,\"id\":\"call-%d\",\"type\":\"function\",\"function\":{\"name\":%q,\"arguments\":%q}}]}}]}\n\n",
			i, i, tool, argument)
	}
	fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":4}}\n\ndata: [DONE]\n\n")
}

func servePrintText(w http.ResponseWriter, answer string) {
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":30,\"completion_tokens\":3,\"prompt_tokens_details\":{\"cached_tokens\":10}}}\n\ndata: [DONE]\n\n", answer)
}
