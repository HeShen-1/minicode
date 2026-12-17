package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/attach"
	"github.com/HeShen-1/minicode/internal/permission"
)

func runtimeFixture(t *testing.T) (string, string, TrustStore) {
	t.Helper()
	base := t.TempDir()
	user := t.TempDir()
	global := filepath.Join(user, "config.toml")
	store := TrustStore{Path: filepath.Join(user, "trust", "trusted_projects.json")}
	t.Setenv("MINICODE_CONFIG", global)
	t.Setenv("MINICODE_TRUST_STORE", store.Path)
	t.Setenv("RUNTIME_TEST_TOKEN", "global-test-key")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	return base, global, store
}

func writeConfigFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeAttachmentLayers(t *testing.T) {
	base, global, store := runtimeFixture(t)
	load := func() RuntimeConfig {
		t.Helper()
		cfg, err := LoadRuntime(base, RuntimeOverrides{})
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if got := load().Attachments; got != attach.DefaultConfig() {
		t.Fatalf("attachment defaults = %+v, want %+v", got, attach.DefaultConfig())
	}
	writeConfigFixture(t, global, `[attachments]
enabled = false
max_bytes = 123456
max_edge = 1024
jpeg_quality = 66
auto_resize = false
svg_to_png = false
formats = ".PNG, jpeg, png"
`)
	writeConfigFixture(t, filepath.Join(base, ".minicode.toml"), "[attachments]\nenabled = true\nmax_edge = 2048\n")
	want := attach.Config{MaxBytes: 123456, MaxEdge: 1024, JPEGQuality: 66, Formats: "png,jpeg"}
	cfg := load()
	if cfg.Attachments != want || !strings.Contains(strings.Join(cfg.Warnings, "\n"), "untrusted project: ignored attachments") {
		t.Fatalf("untrusted project attachments = %+v, warnings = %v, want global %+v and warning", cfg.Attachments, cfg.Warnings, want)
	}
	if err := store.Set(base, true); err != nil {
		t.Fatal(err)
	}
	want.Enabled, want.MaxEdge = true, 2048
	if got := load().Attachments; got != want {
		t.Fatalf("trusted project attachments = %+v, want %+v", got, want)
	}
}

func TestRuntimeAttachmentValidation(t *testing.T) {
	for _, tc := range []struct{ setting, field string }{
		{"unknown = true", "attachments.unknown"},
		{"max_bytes = -1", "attachments.max_bytes"},
		{"max_edge = 1.5", "attachments.max_edge"},
		{"jpeg_quality = 101", "attachments.jpeg_quality"},
		{`formats = "bmp"`, "attachments.formats"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			base, global, _ := runtimeFixture(t)
			writeConfigFixture(t, global, "[attachments]\n"+tc.setting+"\n")
			if _, err := LoadRuntime(base, RuntimeOverrides{}); err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("LoadRuntime error = %v, want %q", err, tc.field)
			}
		})
	}
}

func TestUntrustedProjectModelAliasDiagnostic(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	writeConfigFixture(t, global, `[provider.team]
protocol = "anthropic"
model = "team-model"
`)
	writeConfigFixture(t, filepath.Join(base, ".minicode.toml"), `model = "openai"`)
	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Selection.Name != "team" || cfg.Selection.Model != "team-model" {
		t.Fatalf("untrusted preset changed global selection: %+v", cfg.Selection)
	}
	warnings := strings.Join(cfg.Warnings, "\n")
	if !strings.Contains(warnings, "ignored model selection") || !strings.Contains(warnings, "configured in the global config") ||
		strings.Contains(warnings, "built-in") {
		t.Fatalf("diagnostic must point to globally configured aliases: %q", warnings)
	}
}

func TestRuntimeTrustAndPrecedence(t *testing.T) {
	base, global, store := runtimeFixture(t)
	writeConfigFixture(t, global, `language = "zh"
default_provider = "test"
[provider.test]
protocol = "openai-compat"
base_url = "http://127.0.0.1:7777/v1"
api_key_env = "RUNTIME_TEST_TOKEN"
model = "global-model"
[permissions]
mode = "work"
allow_commands = ["git status"]
deny_commands = ["git push"]
[agent]
max_turns = 7
api_retries = 0
`)
	writeConfigFixture(t, filepath.Join(base, ".minicode.toml"), `language = "en"
default_provider = "test"
[provider.test]
base_url = "http://127.0.0.1:8888/v1"
model = "project-model"
[permissions]
mode = "plan"
allow_commands = ["sh"]
deny_commands = ["git commit"]
protect_paths = ["private/**"]
[agent]
max_turns = 4
[mcp.selected]
command = "never-auto-start"
`)
	writeConfigFixture(t, filepath.Join(base, "secret.env"), "RUNTIME_TEST_WORKSPACE_SECRET=unsafe\n")
	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Trusted || cfg.Selection.Model != "global-model" || !strings.Contains(cfg.Selection.BaseURL, ":7777") ||
		cfg.Mode != permission.ModePlan || cfg.CommandCeiling != permission.ModeWork || cfg.Language != "zh" ||
		cfg.Agent.MaxTurns != 7 || cfg.Agent.APIRetries != 0 || len(cfg.MCP.Servers) != 0 {
		t.Fatalf("untrusted override escaped isolation: %+v", cfg)
	}
	if !reflect.DeepEqual(cfg.Rules.AllowCommands, []string{"git status"}) ||
		!reflect.DeepEqual(cfg.Rules.DenyCommands, []string{"git push", "git commit"}) ||
		!reflect.DeepEqual(cfg.Rules.ProtectPaths, []string{"private/**"}) {
		t.Fatalf("incorrect permission merge: %+v", cfg.Rules)
	}
	for _, key := range []string{"provider", "agent", "mcp", "permissions.allow_commands"} {
		if !strings.Contains(strings.Join(cfg.Warnings, "\n"), key) {
			t.Errorf("missing diagnostic for %s: %v", key, cfg.Warnings)
		}
	}
	if os.Getenv("RUNTIME_TEST_WORKSPACE_SECRET") != "" {
		t.Fatal("workspace secret.env was imported")
	}
	if err := store.Set(base, true); err != nil {
		t.Fatal(err)
	}
	max := 0
	cfg, err = LoadRuntime(base, RuntimeOverrides{Mode: "default", Model: "cli-model", MaxTurns: &max})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Trusted || cfg.Selection.Model != "cli-model" || !strings.Contains(cfg.Selection.BaseURL, ":8888") ||
		cfg.Selection.APIKeyEnv != "RUNTIME_TEST_TOKEN" || cfg.Mode != permission.ModeDefault || cfg.CommandCeiling != "" ||
		cfg.Language != "en" || cfg.Agent.MaxTurns != 0 || cfg.Agent.APIRetries != 0 || len(cfg.MCP.Servers) != 1 {
		t.Fatalf("incorrect trusted field precedence: %+v", cfg)
	}
	for path, want := range map[string]os.FileMode{store.Path: 0o600, filepath.Dir(store.Path): 0o700} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("permissions of %s: %v %v", path, info, err)
		}
	}
	child := filepath.Join(base, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadRuntime(child, RuntimeOverrides{})
	if err != nil || cfg.Trusted {
		t.Fatalf("parent trust leaked to child: %+v, %v", cfg, err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(base, alias); err == nil {
		cfg, err = LoadRuntime(alias, RuntimeOverrides{})
		if err != nil || !cfg.Trusted || cfg.Base != base {
			t.Fatalf("canonical trust disagrees through symlink: %+v, %v", cfg, err)
		}
	}
	if err := store.Set(base, false); err != nil {
		t.Fatal(err)
	}
	if paths, err := store.Projects(); err != nil || len(paths) != 0 {
		t.Fatalf("revocation failed: %v %v", paths, err)
	}
}

func TestRuntimeConfigRejectsInvalidValues(t *testing.T) {
	for _, tc := range []struct{ name, input, field string }{
		{"unknown", "langauge = 'en'", "langauge"},
		{"locale", "language = 'fr'", "language"},
		{"mode", "[permissions]\nmode = 'automatic'", "permissions.mode"},
		{"negative", "[agent]\nmax_turns = -1", "agent.max_turns"},
		{"fraction", "[agent]\nmax_turns = 3.5", "max_turns"},
		{"plaintext", "[provider.bad]\napi_key = 'never-display-this'", "api_key"},
		{"env", "[provider.bad]\napi_key_env = 'token-with-dashes'", "api_key_env"},
		{"endpoint", "[provider.bad]\nbase_url = 'https://alice:never-display-this@local/v1'", "base_url"},
		{"mcp unknown", "[mcp.bad]\ncommand = 'hi'\nwhatever = false", "whatever"},
		{"glob", "[permissions]\nprotect_paths = ['[']", "protect_paths"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, _, _ := runtimeFixture(t)
			writeConfigFixture(t, filepath.Join(base, ".minicode.toml"), tc.input)
			_, err := LoadRuntime(base, RuntimeOverrides{})
			if err == nil || !strings.Contains(err.Error(), tc.field) || strings.Contains(err.Error(), "never-display-this") {
				t.Fatalf("expected safe error naming %s, got %v", tc.field, err)
			}
		})
	}
}

func TestRuntimeConfigRejectsLegacyFields(t *testing.T) {
	cases := []struct {
		name  string
		input string
		field string
	}{
		{"theme", `theme = "plain"`, "theme"},
		{"themes", "[themes.custom]\nbase = \"dark\"\n", "themes"},
		{"ui", "[ui]\nbell = \"never\"\n", "ui"},
		{"keys", "[keys]\nsubmit = \"ctrl+j\"\n", "keys"},
	}
	for _, scope := range []string{"global", "untrusted_project", "trusted_project"} {
		for _, tc := range cases {
			t.Run(scope+"/"+tc.name, func(t *testing.T) {
				base, global, store := runtimeFixture(t)
				target := global
				if scope != "global" {
					target = filepath.Join(base, configFileName)
				}
				if scope == "trusted_project" {
					if err := store.Set(base, true); err != nil {
						t.Fatal(err)
					}
				}
				writeConfigFixture(t, target, tc.input)
				_, err := LoadRuntime(base, RuntimeOverrides{})
				if err == nil {
					t.Fatalf("LoadRuntime(%s %s) succeeded, want unknown configuration fields naming %q", scope, tc.name, tc.field)
				}
				_, fieldsPart, ok := strings.Cut(err.Error(), "unknown configuration fields ")
				if !ok || !strings.Contains(fieldsPart, tc.field) {
					t.Fatalf("LoadRuntime(%s %s) error = %v, want unknown configuration fields list naming %q", scope, tc.name, err, tc.field)
				}
			})
		}
	}
}

func TestRuntimeConfigPlaintextCredentialScoping(t *testing.T) {
	t.Run("unknown legacy table named api_key is reported as unknown field", func(t *testing.T) {
		base, global, _ := runtimeFixture(t)
		writeConfigFixture(t, global, "[themes.api_key]\nbase = \"dark\"\n")
		_, err := LoadRuntime(base, RuntimeOverrides{})
		if err == nil {
			t.Fatal("expected error for [themes.api_key]")
		}
		if strings.Contains(err.Error(), "plaintext credential") {
			t.Fatalf("[themes.api_key] must not be misclassified as plaintext credential: %v", err)
		}
		_, fieldsPart, ok := strings.Cut(err.Error(), "unknown configuration fields ")
		if !ok || !strings.Contains(fieldsPart, "themes.api_key") {
			t.Fatalf("error = %v, want unknown configuration fields naming themes.api_key", err)
		}
	})

	for _, tc := range []struct {
		name  string
		input string
		field string
	}{
		{"top-level api_key", `api_key = "never-display-this"`, "api_key"},
		{"provider api_key", "[provider.demo]\napi_key = \"never-display-this\"\n", "provider.demo.api_key"},
		{"mcp env api_key", "[mcp.docs]\ncommand = \"echo\"\n[mcp.docs.env]\napi_key = \"never-display-this\"\n", "mcp.docs.env.api_key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, global, _ := runtimeFixture(t)
			writeConfigFixture(t, global, tc.input)
			_, err := LoadRuntime(base, RuntimeOverrides{})
			if err == nil || !strings.Contains(err.Error(), "plaintext credential field "+tc.field) || strings.Contains(err.Error(), "never-display-this") {
				t.Fatalf("error = %v, want safe plaintext credential error naming %q", err, tc.field)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		input  string
		field  string
		secret string
	}{
		{"mcp args table element", "[mcp.docs]\ncommand = \"echo\"\nargs = [{api_key = \"SYNTHETIC_ARG_VALUE\"}]\n", "[mcp.docs].args[0]", "SYNTHETIC_ARG_VALUE"},
		{"mcp allow table element", "[mcp]\nallow = [{auth_token = \"SYNTHETIC_ALLOW_VALUE\"}]\n", "[mcp].allow[0]", "SYNTHETIC_ALLOW_VALUE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, global, _ := runtimeFixture(t)
			writeConfigFixture(t, global, tc.input)
			_, err := LoadRuntime(base, RuntimeOverrides{})
			if err == nil || !strings.Contains(err.Error(), tc.field) || strings.Contains(err.Error(), tc.secret) {
				t.Fatalf("error = %v, want type error naming %q without leaking %q", err, tc.field, tc.secret)
			}
		})
	}
}

func TestRuntimePromptUsesEnvironment(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	writeConfigFixture(t, global, "language = 'zh'\n[permissions]\nmode = 'plan'\n")
	writeConfigFixture(t, filepath.Join(base, "AGENTS.md"), "Project-specific behavior.")
	cfg, err := LoadRuntime(base, RuntimeOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	prompt, sources, err := cfg.SystemPrompt(false)
	if err != nil || !reflect.DeepEqual(sources, []string{filepath.Join(base, "AGENTS.md")}) {
		t.Fatalf("instruction sources: %v, %v", sources, err)
	}
	for _, s := range []string{"Operating system: " + runtime.GOOS, "Permission mode: plan", "read-only", "中文", "Project-specific behavior."} {
		if !strings.Contains(prompt, s) {
			t.Errorf("prompt missing %q: %q", s, prompt)
		}
	}
}

func TestCanonicalProjectSymlinkParentAndEmpty(t *testing.T) {
	for _, empty := range []string{"", "   ", "\t"} {
		if _, err := CanonicalProject(empty); err == nil {
			t.Fatalf("CanonicalProject(%q) must fail", empty)
		}
	}

	root := t.TempDir()
	dirA := filepath.Join(root, "A")
	dirB := filepath.Join(root, "B")
	childB := filepath.Join(dirB, "child")
	if err := os.MkdirAll(dirA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(childB, 0o700); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(dirA, "sym")
	if err := os.Symlink(childB, sym); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	canonB, err := CanonicalProject(dirB)
	if err != nil {
		t.Fatal(err)
	}

	// Relative "sym/.." from A must resolve symlink A/sym -> B/child BEFORE "..", yielding B.
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(dirA); err != nil {
		t.Fatal(err)
	}
	got, err := CanonicalProject("sym/..")
	if err != nil {
		t.Fatalf("CanonicalProject(sym/..): %v", err)
	}
	if got != canonB {
		t.Fatalf("CanonicalProject(sym/..) = %q, want physical parent B %q", got, canonB)
	}

	// Running from a symlinked CWD (linkA -> dir1/realA) with relative symlink sym -> ../../dir2/child.
	realA := filepath.Join(root, "dir1", "realA")
	child2 := filepath.Join(root, "dir2", "child")
	if err := os.MkdirAll(realA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(child2, 0o700); err != nil {
		t.Fatal(err)
	}
	linkA := filepath.Join(root, "linkA")
	if err := os.Symlink(realA, linkA); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "dir2", "child"), filepath.Join(realA, "sym")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	canonDir2, err := CanonicalProject(filepath.Join(root, "dir2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(linkA); err != nil {
		t.Fatal(err)
	}
	got2, err := CanonicalProject("sym/..")
	if err != nil {
		t.Fatalf("CanonicalProject(sym/..) from symlinked CWD: %v", err)
	}
	if got2 != canonDir2 {
		t.Fatalf("CanonicalProject(sym/..) from symlinked CWD = %q, want %q", got2, canonDir2)
	}
}

func TestLoadRuntimeMissingAPIKeyActionableError(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CUSTOM_MISSING_KEY", "")

	// Built-in cloud preset missing key.
	_, err := LoadRuntime(base, RuntimeOverrides{Model: "openai"})
	if err == nil {
		t.Fatal("expected error for openai preset with unset OPENAI_API_KEY")
	}
	for _, want := range []string{"openai", "OPENAI_API_KEY", "~/.config/minicode/config.toml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "secret.env") {
		t.Errorf("error must not mention obsolete secret.env: %v", err)
	}

	// Custom provider missing key.
	writeConfigFixture(t, global, `default_provider = "custom"
[provider.custom]
protocol = "openai-compat"
base_url = "https://api.example.com/v1"
api_key_env = "CUSTOM_MISSING_KEY"
model = "custom-model"
`)
	_, err = LoadRuntime(base, RuntimeOverrides{})
	if err == nil {
		t.Fatal("expected error for custom provider with unset CUSTOM_MISSING_KEY")
	}
	for _, want := range []string{"custom", "CUSTOM_MISSING_KEY", "~/.config/minicode/config.toml"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "secret.env") {
		t.Errorf("error must not mention obsolete secret.env: %v", err)
	}

	// Anonymous local openai-compat endpoint (no api_key_env) stays allowed.
	writeConfigFixture(t, global, `default_provider = "local"
[provider.local]
protocol = "openai-compat"
base_url = "http://127.0.0.1:11434/v1"
model = "qwen2.5"
`)
	if _, err := LoadRuntime(base, RuntimeOverrides{}); err != nil {
		t.Fatalf("anonymous local openai-compat endpoint failed: %v", err)
	}
}

func TestRuntimeWebFetchTrust(t *testing.T) {
	base, global, store := runtimeFixture(t)
	project := filepath.Join(base, configFileName)
	load := func() RuntimeConfig {
		t.Helper()
		cfg, err := LoadRuntime(base, RuntimeOverrides{})
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if w := load().WebFetch; w.Enabled || w.TimeoutMS != 15000 || w.MaxBytes != 524288 || w.MaxRedirects != 3 || w.MaxConcurrent != 2 {
		t.Fatalf("defaults %+v", w)
	}
	writeConfigFixture(t, project, `[web_fetch]
enabled=true
allow_hosts=["*.evil.test"]
deny_hosts=["other.test"]
max_concurrent=8`)
	cfg := load()
	if cfg.WebFetch.Enabled || len(cfg.Rules.AllowHosts) != 0 || cfg.WebFetch.MaxConcurrent != 2 {
		t.Fatalf("escalation %+v", cfg.WebFetch)
	}
	for _, key := range []string{"enabled", "allow_hosts", "max_concurrent"} {
		if !strings.Contains(strings.Join(cfg.Warnings, "\n"), "untrusted project: ignored web_fetch."+key) {
			t.Fatal(cfg.Warnings)
		}
	}
	writeConfigFixture(t, global, `[web_fetch]
enabled=true
allow_hosts=["*.Example.COM."]
deny_hosts=["secret.example.com"]
max_redirects=0
timeout_ms=99999
max_bytes=9999999
max_concurrent=99`)
	cfg = load()
	if !cfg.WebFetch.Enabled || cfg.WebFetch.MaxRedirects != 0 || cfg.WebFetch.TimeoutMS != 60000 || cfg.WebFetch.MaxBytes != 2<<20 || cfg.WebFetch.MaxConcurrent != 8 ||
		!reflect.DeepEqual(cfg.Rules.AllowHosts, []string{"*.Example.COM."}) || !reflect.DeepEqual(cfg.Rules.DenyHosts, []string{"secret.example.com", "other.test"}) {
		t.Fatalf("%+v %+v", cfg.WebFetch, cfg.Rules)
	}
	writeConfigFixture(t, project, "web_fetch.enabled=false")
	if load().WebFetch.Enabled {
		t.Fatal("project disable ignored")
	}
	if err := store.Set(base, true); err != nil {
		t.Fatal(err)
	}
	writeConfigFixture(t, project, "[web_fetch]\nallow_hosts=['docs.test']\nmax_redirects=99")
	cfg = load()
	if !cfg.WebFetch.Enabled || cfg.WebFetch.MaxRedirects != 5 || !reflect.DeepEqual(cfg.Rules.AllowHosts, []string{"docs.test"}) {
		t.Fatal(cfg.WebFetch)
	}
}

func TestRuntimeWebFetchInvalid(t *testing.T) {
	base, global, _ := runtimeFixture(t)
	for _, field := range []string{"unknown=true", "enabled=1", "Enabled=true", "timeout_ms=0", "max_concurrent=-1", "max_redirects=-1", "max_bytes=1.5", "allow_hosts=['*']", "deny_hosts=['*.']", "allow_hosts=['ex*.test']", "allow_hosts=['https://foo']", "deny_hosts=['example.com:443']", "allow_hosts=['a..test']", "deny_hosts=['*.127.0.0.1']", "allow_hosts=['bad/path']"} {
		writeConfigFixture(t, global, "[web_fetch]\n"+field)
		if _, err := LoadRuntime(base, RuntimeOverrides{}); err == nil || !strings.Contains(err.Error(), strings.Split(field, "=")[0]) {
			t.Errorf("%s: %v", field, err)
		}
	}
}

func TestRuntimeWebFetchRejectsFoldedKeys(t *testing.T) {
	base, _, _ := runtimeFixture(t)
	for _, key := range []string{"allow_hoſts", "deny_hostſ", "timeout_mſ", "Allow_Hosts"} {
		value := "['docs.test']"
		if key == "timeout_mſ" {
			value = "1"
		}
		writeConfigFixture(t, filepath.Join(base, configFileName), "[web_fetch]\n'"+key+"'="+value)
		if _, err := LoadRuntime(base, RuntimeOverrides{}); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("key %q: %v", key, err)
		}
	}
}
