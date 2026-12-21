package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/buildinfo"
)

func setTestBuildInfo(t *testing.T, ver, commit, date string) {
	t.Helper()
	origVer, origCommit, origDate := buildinfo.Version, buildinfo.Commit, buildinfo.Date
	t.Cleanup(func() {
		buildinfo.Version, buildinfo.Commit, buildinfo.Date = origVer, origCommit, origDate
	})
	buildinfo.Version = ver
	buildinfo.Commit = commit
	buildinfo.Date = date
}

func TestVersionFlagsAndSubcommand(t *testing.T) {
	setTestBuildInfo(t, "v0.9.1", "abc1234def56", "2026-12-21T00:00:00Z")
	wantFull := buildinfo.Current().String() + "\n"

	for _, args := range [][]string{{"--version"}, {"-v"}, {"version"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			root := newRoot()
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(args)
			if err := root.Execute(); err != nil {
				t.Fatalf("Execute(%v) err = %v (stderr=%q)", args, err, stderr.String())
			}
			if stdout.String() != wantFull {
				t.Fatalf("stdout = %q, want %q", stdout.String(), wantFull)
			}
			if stderr.Len() != 0 {
				t.Fatalf("expected empty stderr, got %q", stderr.String())
			}
		})
	}

	t.Run("version --short", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		root := newRoot()
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"version", "--short"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute err = %v", err)
		}
		if stdout.String() != "v0.9.1\n" {
			t.Fatalf("stdout = %q, want %q", stdout.String(), "v0.9.1\n")
		}
	})

	t.Run("version --json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		root := newRoot()
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"version", "--json"})
		if err := root.Execute(); err != nil {
			t.Fatalf("Execute err = %v", err)
		}
		var got buildinfo.Info
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		want := buildinfo.Current()
		if got != want {
			t.Fatalf("JSON info = %+v, want %+v", got, want)
		}
		if !strings.Contains(stdout.String(), "\n  \"version\":") {
			t.Fatalf("expected indented JSON output, got:\n%s", stdout.String())
		}
	})
}

func TestVersionRejectsInvalidUsage(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"short and json conflict", []string{"version", "--short", "--json"}, "--short conflicts with --json"},
		{"extra positional arg on subcommand", []string{"version", "extra"}, "unknown command"},
		{"unknown flag on version", []string{"version", "--bogus"}, "unknown flag"},
		{"unknown flag with root --version", []string{"--version", "--bogus"}, "unknown flag"},
		{"--version combined with -p hi", []string{"--version", "-p", "hi"}, "--version cannot be combined"},
		{"--version combined with -p version", []string{"--version", "-p", "version"}, "--version cannot be combined"},
		{"-v combined with -p sessions", []string{"-v", "-p", "sessions"}, "--version cannot be combined"},
		{"--version combined with --mode", []string{"--version", "--mode", "work"}, "--version cannot be combined"},
		{"-v combined with --resume", []string{"-v", "--resume", "abc"}, "--version cannot be combined"},
		{"-v combined with --continue", []string{"-v", "--continue"}, "--version cannot be combined"},
		{"-v combined with --lang", []string{"-v", "--lang", "zh"}, "--version cannot be combined"},
		{"--version with extra positional arg", []string{"--version", "extra"}, "--version cannot be combined"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			root := newRoot()
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs(tc.args)
			err := root.Execute()
			if err == nil {
				t.Fatalf("Execute(%v) succeeded unexpectedly (stdout=%q)", tc.args, stdout.String())
			}
			if code := cliExitCode(err); code != 2 {
				t.Fatalf("exit code = %d, want 2 (err=%v)", code, err)
			}
			if stdout.Len() != 0 {
				t.Fatalf("expected empty stdout on error, got %q", stdout.String())
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestVersionNonTTYSubprocessWithoutConfigOrKeys(t *testing.T) {
	const child = "MINICODE_TEST_VERSION_SUBPROC"
	if os.Getenv(child) != "" {
		first := slices.Index(os.Args, "--") + 1
		os.Args = append(os.Args[:1], os.Args[first:]...)
		main()
		return
	}

	dir := t.TempDir()
	baseEnv := append(os.Environ(),
		"HOME="+dir, "USERPROFILE="+dir, "XDG_CONFIG_HOME="+dir, "MINI_AGENT_DIR="+dir,
		"MINICODE_CONFIG="+filepath.Join(dir, "missing.toml"),
		"MINICODE_TRUST_STORE="+filepath.Join(dir, "trust.json"),
		"ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=", "OPENAI_API_KEY=",
		child+"=1",
	)

	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantOut  string
	}{
		{"--version exits 0 in non-TTY", []string{"--version"}, 0, "minicode "},
		{"-v exits 0 in non-TTY", []string{"-v"}, 0, "minicode "},
		{"version exits 0 in non-TTY", []string{"version"}, 0, "minicode "},
		{"version --short exits 0 in non-TTY", []string{"version", "--short"}, 0, "\n"},
		{"version --json exits 0 in non-TTY", []string{"version", "--json"}, 0, `"go_version"`},
		{"--version -p hi exits 2", []string{"--version", "-p", "hi"}, 2, ""},
		{"--version -p version exits 2", []string{"--version", "-p", "version"}, 2, ""},
		{"-v -p sessions exits 2", []string{"-v", "-p", "sessions"}, 2, ""},
		{"version --short --json exits 2", []string{"version", "--short", "--json"}, 2, ""},
		{"version extra exits 2", []string{"version", "extra"}, 2, ""},
		{"version --unknown exits 2", []string{"version", "--unknown"}, 2, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			args := append([]string{"-test.run=^TestVersionNonTTYSubprocessWithoutConfigOrKeys$", "--"}, tc.args...)
			cmd := exec.CommandContext(ctx, os.Args[0], args...)
			cmd.Env = baseEnv
			cmd.Stdin = strings.NewReader("")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.Output()

			if tc.wantCode == 0 {
				if err != nil {
					t.Fatalf("expected exit 0, got err=%v stderr=%q", err, stderr.String())
				}
				if !strings.Contains(string(stdout), tc.wantOut) {
					t.Fatalf("stdout %q missing %q", string(stdout), tc.wantOut)
				}
				if stderr.Len() != 0 {
					t.Fatalf("expected empty stderr, got %q", stderr.String())
				}
				return
			}

			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != tc.wantCode {
				t.Fatalf("expected exit %d, got err=%v stdout=%q stderr=%q", tc.wantCode, err, stdout, stderr.String())
			}
			if len(stdout) != 0 {
				t.Fatalf("expected empty stdout on exit %d, got %q", tc.wantCode, stdout)
			}
		})
	}
}
