package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
)

func setupTestConfig(t *testing.T) (base, path string) {
	t.Helper()
	base = t.TempDir()
	path = filepath.Join(base, "user", "config.toml")
	t.Setenv("MINICODE_CONFIG", path)
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(base, "trust.json"))
	return base, path
}

func TestSetupWizardEnglishDefaultsAndSecretRetry(t *testing.T) {
	base, path := setupTestConfig(t)
	t.Setenv("OPENAI_API_KEY", "")
	secrets := []string{"sk-ant-pasted", "sk-pasted", "Bearer pasted-token"}
	in := strings.NewReader("2\n\n\n" + strings.Join(secrets, "\n") + "\n\n\n")
	var out, stderr bytes.Buffer
	written, err := runSetupWizard(in, &out, &stderr, "en", false)
	if !written || err != nil {
		t.Fatalf("written = %v, err = %v, transcript = %q", written, err, out.String())
	}
	for _, expected := range []string{
		"1. anthropic", "2. openai", "3. deepseek", "4. glm", "5. openrouter",
		"6. custom OpenAI-compatible", "7. custom Anthropic-compatible",
		"Base URL [https://api.openai.com/v1]", "Model [gpt-5]", "ENV VAR NAME",
		"[OPENAI_API_KEY]", "Default UI language (en/zh) [en]", `export OPENAI_API_KEY="..."`,
	} {
		if !strings.Contains(out.String(), expected) {
			t.Fatalf("transcript missing %q:\n%s", expected, &out)
		}
	}
	if strings.Contains(out.String(), "Skip setup") || strings.Count(stderr.String(), "never plaintext secrets") != len(secrets) {
		t.Fatalf("unexpected skip option or secret diagnostics:\n%s\n%s", &out, &stderr)
	}
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if strings.Contains(out.String()+stderr.String()+string(doc), secret) {
			t.Fatal("pasted credential appeared in the transcript or config")
		}
	}
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfg, err := config.LoadRuntime(base, config.RuntimeOverrides{})
	if err != nil || cfg.Language != "en" || cfg.Selection.Name != "openai" ||
		cfg.Selection.BaseURL != "https://api.openai.com/v1" || cfg.Selection.Model != "gpt-5" {
		t.Fatalf("language = %q, selection = %+v, err = %v", cfg.Language, cfg.Selection, err)
	}
}

func TestSetupWizardChineseCustomProviders(t *testing.T) {
	for _, tc := range []struct{ choice, protocol string }{{"6", "openai-compat"}, {"7", "anthropic"}} {
		t.Run(tc.protocol, func(t *testing.T) {
			base, _ := setupTestConfig(t)
			const key = "configured-fixture-secret"
			t.Setenv("LAB_API_KEY", key)
			in := strings.NewReader("0\n" + tc.choice +
				"\n../lab\nlab-provider\nhttps://user:pass@localhost/v1\nhttp://localhost:1234/v1\n\nlab-model\nLAB_API_KEY\nfr\nzh\n")
			var out, stderr bytes.Buffer
			written, err := runSetupWizard(in, &out, &stderr, "zh", true)
			if !written || err != nil {
				t.Fatalf("written = %v, err = %v", written, err)
			}
			for _, expected := range []string{"选择模型供应商", "跳过设置", "供应商别名", "服务器地址", "API 密钥环境变量名", "默认界面语言", "配置已保存", "运行：minicode"} {
				if !strings.Contains(out.String(), expected) {
					t.Fatalf("transcript missing %q:\n%s", expected, &out)
				}
			}
			for _, expected := range []string{"供应商编号", "别名只能", "不能包含凭据", "模型不能为空", "界面语言必须"} {
				if !strings.Contains(stderr.String(), expected) {
					t.Fatalf("missing validation for %q:\n%s", expected, &stderr)
				}
			}
			if strings.Contains(out.String()+stderr.String(), key) || strings.Contains(out.String(), "export LAB_API_KEY") {
				t.Fatal("printed an existing credential or asked to export it again")
			}
			cfg, err := config.LoadRuntime(base, config.RuntimeOverrides{})
			want := config.Selection{
				Name: "lab-provider", Protocol: tc.protocol, BaseURL: "http://localhost:1234/v1",
				Model: "lab-model", APIKeyEnv: "LAB_API_KEY",
			}
			if err != nil || cfg.Selection != want || cfg.Language != "zh" {
				t.Fatalf("language = %q, selection = %+v, err = %v", cfg.Language, cfg.Selection, err)
			}
		})
	}
}

func TestSetupWizardCancellationKeepsConfigAbsent(t *testing.T) {
	cases := []struct {
		name, input string
	}{
		{"skip", "s\n"},
		{"closed stdin", ""},
		{"EOF after provider", "1\n"},
		{"EOF before saving language", "2\n\n\n\n"},
		{"Ctrl+C during setup", "6\nlab\n\x03\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, path := setupTestConfig(t)
			var out, stderr bytes.Buffer
			written, err := runSetupWizard(strings.NewReader(tc.input), &out, &stderr, "en", true)
			if written || err != nil || strings.Contains(out.String(), "Saved configuration") {
				t.Fatalf("expected a clean cancellation, written = %v, err = %v, output = %q", written, err, &out)
			}
			if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("cancellation left a config directory or file: %v", err)
			}
		})
	}
}

func TestSetupWizardPreservesExistingConfigWithoutConfirmation(t *testing.T) {
	_, path := setupTestConfig(t)
	prior := config.SetupInput{
		ProviderName: "prior", Protocol: "openai-compat", BaseURL: "http://localhost:1234/v1",
		Model: "prior-model", Language: "zh",
	}
	if err := config.WriteGlobalConfig(path, prior); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	written, err := runSetupWizard(strings.NewReader("2\n\n\n\n\nn\n"), &out, &stderr, "en", false)
	if err != nil || written || !strings.Contains(out.String(), "Replace existing config") {
		t.Fatalf("confirmation transcript = %q, written = %v, err = %v", &out, written, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("declining replacement changed the existing config, read error = %v", err)
	}
}

func TestSetupCommandRouting(t *testing.T) {
	cases := []struct {
		name, input, wantErr, wantPrompt string
		args                             []string
	}{
		{"pipe rejected", "2\n\n\n\n\n", "requires a TTY", "", nil},
		{"unknown language", "", "--lang must be en or zh", "", []string{"--lang", "fr"}},
		{"non-interactive EOF", "", "", "Choose a model provider", []string{"--non-interactive"}},
		{"non-interactive setup", "3\n\n\n\n\n", "", "配置已保存", []string{"--non-interactive", "--lang", "zh"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, path := setupTestConfig(t)
			var out, stderr bytes.Buffer
			cmd := newRoot()
			cmd.SetArgs(append([]string{"setup"}, tc.args...))
			cmd.SetIn(strings.NewReader(tc.input))
			cmd.SetOut(&out)
			cmd.SetErr(&stderr)
			err := cmd.Execute()
			if tc.wantErr != "" {
				if err == nil || cliExitCode(err) != 2 || !strings.Contains(err.Error(), tc.wantErr) || out.Len() > 0 {
					t.Fatalf("expected usage error %q, got err = %v, output = %q", tc.wantErr, err, &out)
				}
			} else if err != nil || !strings.Contains(out.String(), tc.wantPrompt) {
				t.Fatalf("expected %q, got err = %v, output = %q", tc.wantPrompt, err, &out)
			}
			if tc.name == "non-interactive setup" {
				t.Setenv("DEEPSEEK_API_KEY", "test-key")
				cfg, err := config.LoadRuntime(base, config.RuntimeOverrides{})
				if err != nil || cfg.Language != "zh" || cfg.Selection.Name != "deepseek" {
					t.Fatalf("language = %q, provider = %q, err = %v", cfg.Language, cfg.Selection.Name, err)
				}
			} else if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected config creation: %v", err)
			}
		})
	}
}

func TestMaybeFirstRunSetupSkipsPipes(t *testing.T) {
	_, path := setupTestConfig(t)
	var out, stderr bytes.Buffer
	in := strings.NewReader("2\n\n\n\n\n")
	if err := maybeFirstRunSetup(in, &out, &stderr, "en"); err != nil || out.Len()+stderr.Len() != 0 || in.Len() != 6 {
		t.Fatalf("non-TTY first run consumed input or prompted, err = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected config creation: %v", err)
	}
}

func TestFirstRunSetupRouting(t *testing.T) {
	const childBinary = "MINICODE_FIRST_RUN_TEST_BINARY"
	if os.Getenv(childBinary) != "" {
		os.Args = append(os.Args[:1], os.Args[slices.Index(os.Args, "--")+1:]...)
		main()
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("requires util-linux script for PTY")
	}
	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("util-linux script is unavailable")
	}
	for _, tc := range []struct {
		name, args, input, prompt string
		configured, envKey        bool
	}{
		{name: "skip", input: "s\n", prompt: "Skip setup"},
		{name: "EOF", args: "--lang=zh", input: "\x04", prompt: "跳过设置"},
		{name: "existing config", configured: true},
		{name: "existing key", envKey: true},
		{name: "short print", args: "-p hi"},
		{name: "long print", args: "--print hi"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, path := setupTestConfig(t)
			t.Setenv("MINI_AGENT_DIR", base)
			t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
			for _, key := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "DEEPSEEK_API_KEY", "GLM_API_KEY", "OPENROUTER_API_KEY"} {
				t.Setenv(key, "")
			}
			if tc.configured {
				writeUIHostFile(t, path, `language = "en"`)
			}
			if tc.envKey {
				t.Setenv("OPENAI_API_KEY", "local-test-key")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, script, "-qefc", `exec "$MINICODE_FIRST_RUN_TEST_BINARY" -test.run='^TestFirstRunSetupRouting$' -- `+tc.args, os.DevNull)
			cmd.Env = append(os.Environ(), childBinary+"="+os.Args[0])
			cmd.Stdin = strings.NewReader(tc.input)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			text := string(out)
			missingKey := strings.Index(text, "missing API key")
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || missingKey < 0 {
				t.Fatalf("expected normal missing-key diagnostic, got %v:\n%s", err, out)
			}
			if tc.prompt != "" {
				if offer := strings.Index(text, tc.prompt); offer < 0 || offer > missingKey {
					t.Fatalf("expected %q before the runtime diagnostic:\n%s", tc.prompt, out)
				}
			} else if strings.Contains(text, "Choose a model provider") || strings.Contains(text, "选择模型供应商") {
				t.Fatalf("unexpected setup prompt:\n%s", out)
			}
			if !tc.configured {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected config creation: %v", err)
				}
			}
		})
	}
}
