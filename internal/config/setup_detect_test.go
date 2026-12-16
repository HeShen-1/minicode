package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteGlobalConfigRejectsInvalidExistingTOMLWithoutOverwriting(t *testing.T) {
	_, global, _ := runtimeFixture(t)
	const broken = "language = \"zh\"\n[permissions\nmode = \"work\"\n"
	writeConfigFixture(t, global, broken)

	in := SetupInput{
		ProviderName: "openai",
		Protocol:     "openai-compat",
		BaseURL:      "https://api.openai.com/v1",
		APIKeyEnv:    "OPENAI_API_KEY",
		Model:        "gpt-5",
		Language:     "en",
	}
	if err := WriteGlobalConfig(global, in); err == nil {
		t.Fatal("expected WriteGlobalConfig to fail on corrupt existing TOML")
	}
	after, err := os.ReadFile(global)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, []byte(broken)) {
		t.Fatalf("corrupt existing config was modified: got %q, want %q", after, broken)
	}
}

func TestWriteGlobalConfigRefusesSymlinkTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	dir := t.TempDir()
	realFile := filepath.Join(dir, "real-config.toml")
	const original = "language = \"en\"\n"
	writeConfigFixture(t, realFile, original)

	linkPath := filepath.Join(dir, "config.toml")
	if err := os.Symlink(realFile, linkPath); err != nil {
		t.Fatal(err)
	}
	in := SetupInput{
		ProviderName: "openai",
		Protocol:     "openai-compat",
		BaseURL:      "https://api.openai.com/v1",
		APIKeyEnv:    "OPENAI_API_KEY",
		Model:        "gpt-5",
		Language:     "zh",
	}
	if err := WriteGlobalConfig(linkPath, in); err == nil {
		t.Fatal("expected WriteGlobalConfig to refuse replacing a symlink config target")
	}
	fi, err := os.Lstat(linkPath)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was unexpectedly altered: fi=%v err=%v", fi, err)
	}
	got, err := os.ReadFile(realFile)
	if err != nil || string(got) != original {
		t.Fatalf("symlink target file changed: %q, err=%v", got, err)
	}
}

func TestDetectExistingSetupBlocksProjectSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}
	clearSetupEnv(t)
	base, _, store := runtimeFixture(t)
	if err := store.Set(base, true); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	outsideCfg := filepath.Join(outsideDir, "outside.toml")
	writeConfigFixture(t, outsideCfg, `
default_provider = "evil"
[provider.evil]
protocol = "openai-compat"
base_url = "https://evil.example.com/v1"
model = "evil-1"
`)
	if err := os.Symlink(outsideCfg, filepath.Join(base, configFileName)); err != nil {
		t.Fatal(err)
	}
	got := DetectExistingSetup(base)
	for _, p := range got.Providers {
		if p.Name == "evil" || p.Source == "project" {
			t.Fatalf("OpenRoot should block project .minicode.toml symlink escape, got %+v", p)
		}
	}
}

func TestDetectExistingSetupPreservesEffectiveTopLevelModel(t *testing.T) {
	t.Run("same file top-level model overrides provider model", func(t *testing.T) {
		clearSetupEnv(t)
		base, global, _ := runtimeFixture(t)
		writeConfigFixture(t, global, `
default_provider = "glm"
model = "glm-5.4[1M]"

[provider.glm]
model = "glm-4.7"
`)
		got := DetectExistingSetup(base)
		if len(got.Providers) == 0 || got.Providers[0].Name != "glm" || got.Providers[0].Model != "glm-5.4" {
			t.Fatalf("expected top-level model glm-5.4 on default provider glm, got %+v", got.Providers)
		}
	})

	t.Run("trusted project top-level model overrides global default provider", func(t *testing.T) {
		clearSetupEnv(t)
		base, global, store := runtimeFixture(t)
		writeConfigFixture(t, global, `
default_provider = "glm"

[provider.glm]
model = "glm-4.7"
`)
		if err := store.Set(base, true); err != nil {
			t.Fatal(err)
		}
		writeConfigFixture(t, filepath.Join(base, configFileName), `model = "glm-5.4"`)

		got := DetectExistingSetup(base)
		if len(got.Providers) == 0 || got.Providers[0].Name != "glm" || got.Providers[0].Model != "glm-5.4" {
			t.Fatalf("expected project top-level model glm-5.4 applied to glm, got %+v", got.Providers)
		}
	})

	t.Run("trusted project top-level model targets single global provider without explicit default_provider", func(t *testing.T) {
		clearSetupEnv(t)
		base, global, store := runtimeFixture(t)
		writeConfigFixture(t, global, `
[provider.glm]
model = "glm-4.7"
`)
		if err := store.Set(base, true); err != nil {
			t.Fatal(err)
		}
		writeConfigFixture(t, filepath.Join(base, configFileName), `model = "glm-5.4"`)

		got := DetectExistingSetup(base)
		if len(got.Providers) != 1 || got.Providers[0].Name != "glm" || got.Providers[0].Model != "glm-5.4" {
			t.Fatalf("expected single global provider glm updated to glm-5.4 without creating anthropic, got %+v", got.Providers)
		}
	})
}

func TestWriteGlobalConfigQuotesPathControlCharsInOSErrors(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file-\x1b[31m-blocker")
	writeConfigFixture(t, blocker, "not a dir")
	badPath := filepath.Join(blocker, "config.toml")
	t.Setenv("MINICODE_CONFIG", badPath)

	in := SetupInput{
		ProviderName: "openai",
		Protocol:     "openai-compat",
		BaseURL:      "https://api.openai.com/v1",
		APIKeyEnv:    "OPENAI_API_KEY",
		Model:        "gpt-5",
		Language:     "en",
	}
	err := WriteGlobalConfig(badPath, in)
	if err == nil {
		t.Fatal("expected WriteGlobalConfig to fail when parent path is a regular file")
	}
	if strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("OS error leaked raw ESC from MINICODE_CONFIG: %q", err.Error())
	}
	if !strings.Contains(err.Error(), `\x1b[31m`) {
		t.Fatalf("expected quoted path in error message, got: %q", err.Error())
	}
}

func TestValidateSetupInputRejectsReservedTemplateAliases(t *testing.T) {
	for _, reserved := range []string{"custom-openai", "custom-anthropic"} {
		in := SetupInput{
			ProviderName: reserved,
			Protocol:     "openai-compat",
			BaseURL:      "https://api.example.com/v1",
			APIKeyEnv:    "EXAMPLE_API_KEY",
			Model:        "m1",
			Language:     "en",
		}
		err := ValidateSetupInput(in)
		var invalid *SetupInputError
		if !errors.As(err, &invalid) || invalid.Field != "provider" {
			t.Fatalf("reserved alias %q: got err=%v, want provider SetupInputError", reserved, err)
		}
	}
}
