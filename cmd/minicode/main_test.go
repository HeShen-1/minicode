package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/spf13/cobra"
)

func TestRootCLIRoutingAndMissingAPIKey(t *testing.T) {
	const child = "MINICODE_TEST_CLI_ROUTE"
	if route := os.Getenv(child); route != "" {
		first := slices.Index(os.Args, "--") + 1
		os.Args = append(os.Args[:1], os.Args[first:]...)
		if route == "interactive" {
			root := newRoot()
			root.RunE = func(cmd *cobra.Command, _ []string) error { return runNewUI(cmd) }
			if err := root.Execute(); err != nil {
				os.Exit(cliExitCode(err))
			}
			return
		}
		main()
		return
	}

	dir := t.TempDir()
	baseEnv := append(os.Environ(),
		"HOME="+dir, "USERPROFILE="+dir, "XDG_CONFIG_HOME="+dir, "MINI_AGENT_DIR="+dir,
		"MINICODE_CONFIG="+filepath.Join(dir, "missing.toml"),
		"MINICODE_TRUST_STORE="+filepath.Join(dir, "trust.json"),
		"ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=",
		"ANTHROPIC_BASE_URL=http://127.0.0.1:1",
	)
	cases := []struct {
		name, route string
		code        int
		args        []string
		wantErr     []string
	}{
		{"non-tty requires -p", "root", 2, nil, []string{"-p/--print"}},
		{"non-tty flags still require -p", "root", 2, []string{"--no-session", "--model=x"}, []string{"-p/--print"}},
		{"removed legacy-ui flag rejected", "root", 2, []string{"--legacy-ui"}, []string{"unknown flag", "--legacy-ui"}},
		{"removed theme flag rejected", "root", 2, []string{"--theme=plain"}, []string{"unknown flag", "--theme"}},
		{"print conflicts with lang", "root", 2, []string{"-p", "hi", "--lang=zh"}, []string{"--print conflicts with --lang"}},
		{"interactive rejects timeout", "interactive", 2, []string{"--timeout=1s"}, []string{"--timeout requires --print"}},
		{"print missing api key gives actionable error", "root", 1, []string{"-p", "hi"}, []string{"default", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "~/.config/minicode/config.toml"}},
		{"named openai preset missing key skips secret.env", "root", 1, []string{"--model", "openai", "-p", "hi"}, []string{"openai", "OPENAI_API_KEY", "~/.config/minicode/config.toml"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			args := append([]string{"-test.run=^TestRootCLIRoutingAndMissingAPIKey$", "--"}, tc.args...)
			cmd := exec.CommandContext(ctx, os.Args[0], args...)
			cmd.Env = append(slices.Clone(baseEnv), "OPENAI_API_KEY=", child+"="+tc.route)
			cmd.Stdin = strings.NewReader("hi\n")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.Output()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.code || len(stdout) != 0 {
				t.Fatalf("expected exit %d and empty stdout, got err=%v stdout=%q stderr=%q",
					tc.code, err, stdout, stderr.String())
			}
			for _, want := range tc.wantErr {
				if !strings.Contains(stderr.String(), want) {
					t.Fatalf("stderr missing %q:\n%s", want, stderr.String())
				}
			}
			if strings.Contains(stderr.String(), "secret.env") {
				t.Fatalf("stderr must not mention obsolete secret.env:\n%s", stderr.String())
			}
		})
	}

	t.Run("custom api_key_env missing key skips secret.env", func(t *testing.T) {
		customCfg := filepath.Join(dir, "custom.toml")
		if err := os.WriteFile(customCfg, []byte(`default_provider = "custom"
[provider.custom]
protocol = "openai-compat"
base_url = "https://api.example.com/v1"
api_key_env = "CUSTOM_MISSING_KEY"
model = "custom-model"
`), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRootCLIRoutingAndMissingAPIKey$", "--", "-p", "hi")
		cmd.Env = append(slices.Clone(baseEnv), "MINICODE_CONFIG="+customCfg, "CUSTOM_MISSING_KEY=", child+"=root")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := cmd.Output()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || len(stdout) != 0 {
			t.Fatalf("expected exit 1 and empty stdout, got err=%v stdout=%q stderr=%q", err, stdout, stderr.String())
		}
		for _, want := range []string{"custom", "CUSTOM_MISSING_KEY", "~/.config/minicode/config.toml"} {
			if !strings.Contains(stderr.String(), want) {
				t.Fatalf("stderr missing %q:\n%s", want, stderr.String())
			}
		}
		if strings.Contains(stderr.String(), "secret.env") {
			t.Fatalf("stderr must not mention obsolete secret.env:\n%s", stderr.String())
		}
	})
}

func TestRuntimeModelAuthValidation(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	t.Setenv("CUSTOM_MISSING_KEY", "")

	// Default anthropic provider without key returns actionable error.
	_, err := runtimeModel(config.RuntimeConfig{
		Selection: config.Selection{Name: "default", Protocol: "anthropic", Model: "glm-5.3-flash"},
	})
	if err == nil {
		t.Fatal("expected error for default anthropic without API key")
	}
	for _, want := range []string{"default", "glm-5.3-flash", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "~/.config/minicode/config.toml"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error missing %q: %v", want, err)
		}
	}

	// Named APIKeyEnv unset returns actionable error naming the env var.
	_, err = runtimeModel(config.RuntimeConfig{
		Selection: config.Selection{Name: "deepseek", Protocol: "openai-compat", BaseURL: "https://api.deepseek.com", APIKeyEnv: "CUSTOM_MISSING_KEY", Model: "deepseek-chat"},
	})
	if err == nil || !strings.Contains(err.Error(), "CUSTOM_MISSING_KEY") || !strings.Contains(err.Error(), "deepseek") {
		t.Fatalf("expected error naming CUSTOM_MISSING_KEY and deepseek, got %v", err)
	}

	// Anonymous openai-compat backend (empty APIKeyEnv, e.g. ollama) remains allowed.
	if _, err := runtimeModel(config.RuntimeConfig{
		Selection: config.Selection{Name: "ollama", Protocol: "openai-compat", BaseURL: "http://127.0.0.1:11434/v1", Model: "qwen2.5"},
	}); err != nil {
		t.Fatalf("anonymous openai-compat backend failed unexpectedly: %v", err)
	}
}

func TestSubcommandsRegisteredAndHelp(t *testing.T) {
	var rootHelp bytes.Buffer
	root := newRoot()
	root.SetOut(&rootHelp)
	root.SetArgs([]string{"--help"})
	if err := root.Execute(); err != nil {
		t.Fatalf("root --help: %v", err)
	}
	helpText := rootHelp.String()
	for _, sub := range []string{"inspect", "trust", "untrust", "sessions", "stats", "eval", "version"} {
		if !strings.Contains(helpText, sub) {
			t.Errorf("root --help missing subcommand %q:\n%s", sub, helpText)
		}
		var subOut bytes.Buffer
		cmd := newRoot()
		cmd.SetOut(&subOut)
		cmd.SetArgs([]string{sub, "--help"})
		if err := cmd.Execute(); err != nil {
			t.Errorf("%s --help failed: %v", sub, err)
		}
	}
	for _, retired := range []string{"--legacy-ui", "--theme"} {
		if strings.Contains(helpText, retired) {
			t.Errorf("root --help still exposes retired flag %q", retired)
		}
	}
}

func TestListSessionsOutput(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("MINI_AGENT_DIR", filepath.Join(root, "proj"))

	cwd := filepath.Join(root, "proj")
	dir := filepath.Join(root, ".minicode", "sessions", sessions.ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := `{"type":"session_meta","ts":"2026-11-16T15:30:00+08:00","cwd":"%[1]s","started_at":"2026-11-16T15:30:00+08:00","profile":"default","model":"glm-5.3-flash"}` + "\n"
	msg := `{"type":"message","ts":"2026-11-16T15:30:01+08:00","message":{"role":"user","blocks":[{"type":"text","text":"冒烟测试首问"}]}}` + "\n"
	ans := `{"type":"message","ts":"2026-11-16T15:30:05+08:00","message":{"role":"assistant","blocks":[{"type":"text","text":"好的"}]}}` + "\n"
	body := fmt.Sprintf(meta, cwd) + msg + ans
	if err := os.WriteFile(filepath.Join(dir, "20261116-153000_smoke.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := listSessions(&out); err != nil {
		t.Fatalf("listSessions: %v", err)
	}
	line := out.String()
	for _, want := range []string{"2026-11-16 15:30:00", "20261116-153000_smoke", "冒烟测试首问"} {
		if !strings.Contains(line, want) {
			t.Fatalf("sessions output missing %q:\n%s", want, line)
		}
	}
}

func TestListSessionsCapsLongSummary(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("MINI_AGENT_DIR", filepath.Join(root, "proj"))

	cwd := filepath.Join(root, "proj")
	dir := filepath.Join(root, ".minicode", "sessions", sessions.ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("这是一个很长的问题用来测试摘要限长", 8)
	meta := `{"type":"session_meta","ts":"2026-11-17T09:00:00+08:00","cwd":"%[1]s","started_at":"2026-11-17T09:00:00+08:00","profile":"default","model":"glm-5.3-flash"}` + "\n"
	msg := fmt.Sprintf(`{"type":"message","ts":"2026-11-17T09:00:01+08:00","message":{"role":"user","blocks":[{"type":"text","text":%q}]}}`+"\n", long)
	body := fmt.Sprintf(meta, cwd) + msg
	if err := os.WriteFile(filepath.Join(dir, "20261117-090000_long.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := listSessions(&out); err != nil {
		t.Fatalf("listSessions: %v", err)
	}
	line := out.String()
	if strings.Contains(line, long) {
		t.Fatal("完整长首问不得整段打出(会把列挤乱)")
	}
	if !strings.Contains(line, "…") {
		t.Fatalf("截断摘要必须带 … 标记, got %q", line)
	}
	prefix := string([]rune(long)[:40]) + "…"
	if !strings.Contains(line, prefix) {
		t.Fatalf("应显示 40 rune 前缀 + …, 缺 %q:\n%s", prefix, line)
	}
}

func TestListSessionsEmptyProject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MINI_AGENT_DIR", filepath.Join(t.TempDir(), "proj"))

	var out bytes.Buffer
	if err := listSessions(&out); err != nil {
		t.Fatalf("listSessions: %v", err)
	}
	if !strings.Contains(out.String(), "还没有历史会话") {
		t.Fatalf("empty project must print guidance, got %q", out.String())
	}
}

func TestListSessionsSanitizesANSIAndNewlines(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	cwd := filepath.Join(root, "proj")
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MINI_AGENT_DIR", cwd)

	evil := "\x1b[31mred\x1b[0m\x1b]52;c;ZGF0YQ==\x07\nline2\r\nline3"
	rec := sessions.New(filepath.Join(root, ".minicode", "sessions"))
	rec.Open(sessions.Meta{Cwd: cwd, StartedAt: time.Date(2026, 11, 17, 9, 0, 0, 0, time.Local), Profile: "default", Model: "glm-5.3-flash"}, evil)
	rec.Message(llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: evil}}})
	rec.Close()

	var out bytes.Buffer
	if err := listSessions(&out); err != nil {
		t.Fatalf("listSessions: %v", err)
	}
	got := out.String()
	if strings.Contains(got, "\x1b") || strings.Contains(got, "\x07") || strings.Contains(got, "\r") {
		t.Fatalf("listSessions leaked control characters: %q", got)
	}
	if strings.Count(got, "\n") != 1 {
		t.Fatalf("listSessions leaked extra newlines: %q", got)
	}
	if !strings.Contains(got, "red line2 line3") {
		t.Fatalf("listSessions lost sanitized text: %q", got)
	}
}
