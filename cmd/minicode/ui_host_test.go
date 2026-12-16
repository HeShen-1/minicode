package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/ui"
	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
)

func TestUIHostInteractive(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	release := make(chan struct{})
	type message struct {
		Role       string
		Content    string
		ToolCallID string `json:"tool_call_id"`
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Stream   bool
			Messages []message
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			http.Error(w, "bad mock request", http.StatusBadRequest)
			return
		}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Initial sample read."},"finish_reason":"stop"}]}`)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		switch {
		case strings.Contains(last.Content, "sample.txt:1") && last.Role == "user":
			writeUISSE(w, "live-stream", "", nil)
			w.(http.Flusher).Flush()
			select {
			case <-release:
				writeUISSE(w, " complete", "stop", nil)
			case <-r.Context().Done():
			}
		case last.Content == "edit case":
			writeUISSE(w, "", "tool_calls", uiToolCall("read_file", `{"path":"sample.txt"}`))
		case last.ToolCallID == "ui-read_file":
			writeUISSE(w, "", "tool_calls", uiToolCall("edit_file", `{"path":"sample.txt","old_string":"OLD_BODY","new_string":"NEW_BODY"}`))
		case last.ToolCallID == "ui-edit_file":
			writeUISSE(w, "edit-confirmed", "stop", nil)
		case strings.HasPrefix(last.Content, "command "):
			if last.Content == "command fresh" && slices.ContainsFunc(req.Messages, func(m message) bool {
				return m.Content == "command grant"
			}) {
				t.Error("/new sent history from the previous session")
			}
			writeUISSE(w, "", "tool_calls", uiToolCall("run_command", `{"command":"touch cli-marker"}`))
		case last.Role == "tool":
			writeUISSE(w, "command-returned", "stop", nil)
		case last.Content == "check restored":
			var restored bool
			for _, m := range req.Messages {
				restored = restored || m.Content == "command grant"
			}
			if !restored || req.Model != "mock-other" {
				t.Errorf("request after /resume and /model has restored=%t, model=%q", restored, req.Model)
			}
			writeUISSE(w, "restored-confirmed", "stop", nil)
		default:
			t.Errorf("unexpected stream prompt %q", last.Content)
			http.Error(w, "unexpected stream prompt", http.StatusBadRequest)
		}
	}))
	defer mock.Close()
	base := setupUIHostConfig(t, mock.URL)
	writeUIHostFile(t, filepath.Join(base, "sample.txt"), "OLD_BODY\n")
	writeUIHostFile(t, filepath.Join(base, "vendor", "sample-hidden.txt"), "ignored")

	engine, opts, diag := openUIHost(t, "--lang=en")
	defer engine.Close()
	if opts.Lang != i18n.LangEN || !strings.Contains(diag, "untrusted project: ignored language") {
		t.Fatalf("host language=%s, diagnostics=%q", opts.Lang, diag)
	}
	if strings.Count(diag, `hint: run "minicode trust" to trust this project`) != 1 {
		t.Fatalf("expected exactly one trust hint in diagnostics, got %q", diag)
	}
	files, err := opts.ListFiles(ctx)
	if err != nil || !slices.Equal(files, []string{"sample.txt"}) {
		t.Fatalf("workspace files = %v, %v", files, err)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err := opts.ListFiles(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("list files ignored cancellation: %v", err)
	}

	input, keys := io.Pipe()
	defer keys.Close()
	var output uiHostOutput
	opts.Input, opts.Output = input, &output
	opts.InitialWidth, opts.InitialHeight = 120, 24
	start := time.Now()
	var clockOffset atomic.Int64
	opts.Now = func() time.Time { return start.Add(time.Duration(clockOffset.Load())) }
	done := make(chan struct{})
	var uiErr error
	go func() {
		uiErr = ui.Run(ctx, opts)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	send := func(keysText string) int {
		t.Helper()
		from := output.mark()
		if _, err := io.WriteString(keys, keysText); err != nil {
			t.Fatal(err)
		}
		return from
	}
	wait := func(from int, value string) string {
		t.Helper()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			got := output.since(from)
			if strings.Contains(got, value) {
				return got
			}
			select {
			case <-ctx.Done():
				t.Fatalf("wanted %q after byte %d, saw %q", value, from, got)
			case <-ticker.C:
			}
		}
	}
	slash := func(command, want string) string {
		t.Helper()
		return wait(send(command+"\r"), want)
	}
	turn := func(from int, want string) string {
		t.Helper()
		out := wait(from, want)
		wait(from, "ready")
		return out
	}
	approve := func(key string) {
		t.Helper()
		// 推进审批保护窗，不把键盘确认测试绑在调度耗时上。
		clockOffset.Add(int64(time.Second))
		send(key)
	}

	wait(0, "ready")
	slash("/inspect", "No inspect records available")
	slash("/compact", "Nothing to compact")
	slash("/mcp", "No MCP servers configured")
	wait(send("@sample"), "sample.txt")
	index := send("\t:1\r")
	wait(index, "live-stream")
	close(release)
	turn(index, "live-stream complete")

	index = send("edit case\r")
	got := turn(index, "edit-confirmed")
	del, add := strings.Index(got, "- OLD_BODY"), strings.Index(got, "+ NEW_BODY")
	if del < 0 || add <= del {
		t.Fatalf("missing ordered inline diff: %q", got)
	}
	if got, err := os.ReadFile(filepath.Join(base, "sample.txt")); err != nil || string(got) != "NEW_BODY\n" {
		t.Fatalf("edit did not run: %q, %v", got, err)
	}
	id := engine.SessionID()
	if id == "" {
		t.Fatal("interactive turn did not record a session")
	}
	slash("/inspect --turn 2", "3 requests · 0 compactions · 2 tools")
	slash("/resume", "·  2 turns")
	slash("/model", "Provider aliases:")
	slash("/model other", "Model: mock-other")
	slash("/mode work", "Mode: work")
	slash("/mode invalid", "未知权限档位")
	if engine.Mode() != permission.ModeWork {
		t.Fatalf("invalid /mode changed mode to %s", engine.Mode())
	}
	slash("/mode default", "Mode: default")
	slash("/compact", "(manual)")
	report, err := readInspection(sessions.Dir(), base, id, 2)
	if err != nil || len(report.Compactions) != 1 || report.Compactions[0].Replaced == nil ||
		report.Compactions[0].TokensAfter >= report.Compactions[0].TokensBefore {
		t.Fatalf("manual compaction did not shorten and persist history: %+v, %v", report.Compactions, err)
	}

	index = send("command once\r")
	wait(index, "Approval required")
	got = wait(index, "Always")
	for _, choice := range []string{"Deny", "Once", "Session", "Always"} {
		if !strings.Contains(got, choice) {
			t.Fatalf("approval bar missing %q: %q", choice, got)
		}
	}
	marker := filepath.Join(base, "cli-marker")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("command ran before approval: %v", err)
	}
	approve("y")
	turn(index, "command-returned")
	if err := os.Remove(marker); err != nil {
		t.Fatal("once-approved command did not write marker", err)
	}
	index = send("command grant\r")
	wait(index, "Approval required")
	approve("s")
	turn(index, "command-returned")
	if err := os.Remove(marker); err != nil {
		t.Fatal("approved command did not write marker", err)
	}
	turn(send("command repeat\r"), "command-returned")
	if err := os.Remove(marker); err != nil {
		t.Fatal("remembered command did not write marker", err)
	}
	slash("/lang zh", i18n.For(i18n.LangZH).SlashLangChanged)
	slash("/new", i18n.For(i18n.LangZH).SlashClearedWithGrants)
	slash("/lang en", i18n.For(i18n.LangEN).SlashLangChanged)
	if engine.SessionID() != "" {
		t.Fatalf("/new retained session %q", engine.SessionID())
	}
	index = send("command fresh\r")
	wait(index, "Approval required")
	send("n")
	turn(index, "command-returned")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("denied command created marker or stat failed: %v", err)
	}
	index = send("command persist\r")
	wait(index, "Approval required")
	approve("a")
	turn(index, "command-returned")
	alwaysReport, err := readInspection(sessions.Dir(), base, engine.SessionID(), 2)
	if err != nil || len(alwaysReport.Tools) != 1 || !alwaysReport.Tools[0].Persisted {
		t.Fatalf("always-approved command did not persist its grant: %+v, %v", alwaysReport.Tools, err)
	}

	slash("/resume "+id, "Resumed "+id)
	if engine.SessionID() != id {
		t.Fatalf("/resume selected %q, wanted %q", engine.SessionID(), id)
	}
	turn(send("check restored\r"), "restored-confirmed")
	send("/exit\r")
	select {
	case <-done:
		if uiErr != nil {
			t.Fatalf("/exit returned %v", uiErr)
		}
	case <-ctx.Done():
		t.Fatal("/exit did not return")
	}
}

func TestUIHostListFilesSkipsUnreadableDirectory(t *testing.T) {
	base := t.TempDir()
	unreadable := filepath.Join(base, "a-blocked")
	writeUIHostFile(t, filepath.Join(unreadable, "hidden.txt"), "")
	writeUIHostFile(t, filepath.Join(base, "z-visible.txt"), "")
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(unreadable, 0o700); err != nil {
			t.Error(err)
		}
	})
	if _, err := os.ReadDir(unreadable); !os.IsPermission(err) {
		t.Skipf("cannot enforce a directory permission failure: %v", err)
	}
	files, err := (uiHost{base: base}).listFiles(context.Background())
	if err != nil || !slices.Equal(files, []string{"z-visible.txt"}) {
		t.Fatalf("listing with unreadable child: %v, %v", files, err)
	}
	if files, err := (uiHost{base: unreadable}).listFiles(context.Background()); !os.IsPermission(err) {
		t.Fatalf("listing unreadable root: %v, %v", files, err)
	}
}

func TestUIHostStartupFlagsAndSessions(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeUISSE(w, "startup-test-answer", "stop", nil)
	}))
	defer mock.Close()
	base := setupUIHostConfig(t, mock.URL)

	first, opts, diag := openUIHost(t, "--continue", "--max-turns=1", "--model=other")
	t.Cleanup(first.Close)
	if opts.Lang != i18n.LangZH || opts.ModelName != "mock-other" || first.Config().Agent.MaxTurns != 1 ||
		!strings.Contains(diag, "No previous session") {
		t.Fatalf("startup options lang=%s model=%s max turns=%d diagnostics=%q", opts.Lang, opts.ModelName, first.Config().Agent.MaxTurns, diag)
	}
	result := first.RunTurn(context.Background(), runner.TurnRequest{Prompt: "save startup"}, nil, nil)
	first.Close()
	if result.Outcome != runner.TurnOK || result.SessionID == "" {
		t.Fatalf("failed to record startup fixture: %+v", result)
	}
	for _, flags := range [][]string{{"--continue"}, {"--resume", result.SessionID[:len(result.SessionID)-2]}} {
		engine, _, diag := openUIHost(t, flags...)
		t.Cleanup(engine.Close)
		if engine.SessionID() != result.SessionID || !strings.Contains(diag, result.SessionID) {
			t.Fatalf("%v restored %q diagnostics=%q", flags, engine.SessionID(), diag)
		}
		engine.Close()
	}

	writeUIHostFile(t, filepath.Join(base, ".minicode.toml"), "[permissions]\nmode = 'plan'\n")
	disabled, opts, _ := openUIHost(t, "--no-session")
	defer disabled.Close()
	ctx := context.Background()
	mode, desc, err := opts.Hooks.OnMode(ctx, "yolo")
	if mode != "yolo" || err != nil || !strings.Contains(desc, "subject to default policy") {
		t.Fatalf("mode change hid untrusted command ceiling: %q %q %v", mode, desc, err)
	}
	if result := disabled.RunTurn(ctx, runner.TurnRequest{Prompt: "unsaved"}, nil, nil); result.Outcome != runner.TurnOK || result.SessionID != "" {
		t.Fatalf("--no-session recorded a turn or failed: %+v", result)
	}
	if out, err := opts.Hooks.OnInspect(ctx, ""); err != nil || !strings.Contains(out, "recording is disabled") {
		t.Fatalf("--no-session inspect = %q, %v", out, err)
	}
	for _, tc := range []struct {
		flags []string
		want  string
	}{
		{[]string{"--lang=fr"}, "unknown language"},
		{[]string{"--lang="}, "unknown language"},
		{[]string{"--mode=invalid"}, "invalid"},
		{[]string{"--model="}, "requires a model"},
		{[]string{"--max-turns=-1"}, "nonnegative"},
		{[]string{"--resume", "missing"}, "resume \"missing\""},
		{[]string{"--resume", result.SessionID, "--continue"}, "choose either"},
		{[]string{"--no-session", "--continue"}, "conflicts"},
	} {
		_, _, err := newUIHost(uiHostCommand(t, io.Discard, tc.flags))
		if err == nil || cliExitCode(err) != 2 || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("flags %v returned %v, want usage error containing %q", tc.flags, err, tc.want)
		}
	}
	for _, input := range []string{"--turn", "--turn=0", "-1", "1 2", "foo"} {
		if _, err := opts.Hooks.OnInspect(ctx, input); err == nil {
			t.Errorf("/inspect accepted %q", input)
		}
	}
}

func setupUIHostConfig(t *testing.T, endpoint string) string {
	t.Helper()
	base, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("MINI_AGENT_DIR", base)
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))
	t.Setenv("MINICODE_CONFIG", filepath.Join(home, "config.toml"))
	t.Setenv("UI_HOST_TEST_TOKEN", "local-test-auth")
	t.Setenv("TERM", "xterm-256color")
	lines, chars := history.Limits()
	t.Cleanup(func() { history.SetLimits(lines, chars) })
	writeUIHostFile(t, config.BaseDir()+"/.minicode.toml", "language = 'en'\n")
	writeUIHostFile(t, filepath.Join(home, "config.toml"), fmt.Sprintf(`
language = "zh"
default_provider = "mock"
[provider.mock]
protocol = "openai-compat"
base_url = %q
api_key_env = "UI_HOST_TEST_TOKEN"
model = "mock-start"
[provider.other]
protocol = "openai-compat"
base_url = %q
api_key_env = "UI_HOST_TEST_TOKEN"
model = "mock-other"
[agent]
api_retries = 0
`, endpoint, endpoint))
	return base
}

func openUIHost(t *testing.T, flags ...string) (*runner.Engine, ui.Options, string) {
	t.Helper()
	var stderr strings.Builder
	engine, opts, err := newUIHost(uiHostCommand(t, &stderr, flags))
	if err != nil {
		t.Fatal(err)
	}
	return engine, opts, stderr.String()
}

func uiHostCommand(t *testing.T, stderr io.Writer, flags []string) *cobra.Command {
	t.Helper()
	cmd := newRoot()
	cmd.SetErr(stderr)
	if err := cmd.ParseFlags(flags); err != nil {
		t.Fatal(err)
	}
	return cmd
}

func writeUIHostFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func uiToolCall(name, args string) []map[string]any {
	return []map[string]any{{
		"index": 0, "id": "ui-" + name, "type": "function",
		"function": map[string]string{"name": name, "arguments": args},
	}}
}

func writeUISSE(w http.ResponseWriter, text, stop string, calls []map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	delta := map[string]any{"content": text}
	if len(calls) > 0 {
		delta["tool_calls"] = calls
	}
	data, _ := json.Marshal(map[string]any{
		"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": stop}},
	})
	fmt.Fprintf(w, "data: %s\n\n", data)
	if stop != "" {
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
}

type uiHostOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *uiHostOutput) Write(data []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(data)
}

func (o *uiHostOutput) mark() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Len()
}

func (o *uiHostOutput) since(mark int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return ansi.Strip(string(o.buf.Bytes()[mark:]))
}

func TestUIHostImageAttachmentEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.SetRGBA(0, 0, color.RGBA{12, 34, 56, 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := pngBuf.Bytes()
	wantB64 := base64.StdEncoding.EncodeToString(pngBytes)

	var seenImageURL atomic.Value
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		last := req.Messages[len(req.Messages)-1]
		var parts []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		}
		if err := json.Unmarshal(last.Content, &parts); err == nil {
			for _, p := range parts {
				if p.Type == "image_url" && p.ImageURL != nil {
					seenImageURL.Store(p.ImageURL.URL)
				}
			}
		}
		writeUISSE(w, "image-received", "stop", nil)
	}))
	defer mock.Close()

	base := setupUIHostConfig(t, mock.URL)
	shotPath := filepath.Join(base, "shot.png")
	if err := os.WriteFile(shotPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	engine, opts, _ := openUIHost(t, "--lang=en")
	defer engine.Close()
	if opts.PasteImage == nil || opts.AttachFile == nil {
		t.Fatal("host did not wire PasteImage/AttachFile callbacks")
	}
	if _, err := opts.AttachFile(ctx, "../outside.png"); err == nil {
		t.Fatal("AttachFile allowed workspace traversal")
	}

	input, keys := io.Pipe()
	defer keys.Close()
	var output uiHostOutput
	opts.Input, opts.Output = input, &output
	opts.InitialWidth, opts.InitialHeight = 100, 24

	done := make(chan struct{})
	var uiErr error
	go func() {
		uiErr = ui.Run(ctx, opts)
		close(done)
	}()
	defer func() {
		cancel()
		_ = keys.Close()
		<-done
	}()

	waitText := func(from int, want string) {
		t.Helper()
		for {
			if strings.Contains(output.since(from), want) {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %q, saw %q", want, output.since(from))
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	waitText(0, "ready")
	mark := output.mark()
	_, _ = io.WriteString(keys, "/attach shot.png\r")
	waitText(mark, "shot.png")
	mark = output.mark()
	_, _ = io.WriteString(keys, "describe shot\r")
	waitText(mark, "image-received")
	waitText(mark, "ready")
	_, _ = io.WriteString(keys, "/exit\r")
	select {
	case <-done:
		if uiErr != nil {
			t.Fatalf("/exit returned %v", uiErr)
		}
	case <-ctx.Done():
		t.Fatal("/exit did not return")
	}

	gotURL, _ := seenImageURL.Load().(string)
	if gotURL != "data:image/png;base64,"+wantB64 {
		t.Fatalf("HTTP LLM request missing attached PNG image_url, got %q", gotURL)
	}

	jsonlPath, err := sessions.FindAuditSession(sessions.Dir(), base, engine.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	rawJSONL, err := os.ReadFile(jsonlPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawJSONL, []byte(wantB64)) {
		t.Fatal("JSONL bloated with inline base64 image instead of sidecar ref")
	}
	sum := sha256.Sum256(pngBytes)
	sidecarName := hex.EncodeToString(sum[:]) + ".bin"
	if !bytes.Contains(rawJSONL, []byte(sidecarName)) {
		t.Fatalf("JSONL missing sidecar ref %q", sidecarName)
	}
	sidecarBytes, err := os.ReadFile(filepath.Join(filepath.Dir(jsonlPath), "attachments", sidecarName))
	if err != nil || !bytes.Equal(sidecarBytes, pngBytes) {
		t.Fatalf("sidecar file mismatch: err=%v len=%d want=%d", err, len(sidecarBytes), len(pngBytes))
	}
	report, err := readInspection(sessions.Dir(), base, engine.SessionID(), 1)
	if err != nil || len(report.Requests) != 1 || len(report.Requests[0].AttachmentBytes) != 1 || report.Requests[0].AttachmentBytes[0] != int64(len(pngBytes)) {
		t.Fatalf("inspect attachment audit mismatch: err=%v reqs=%+v", err, report.Requests)
	}
}
