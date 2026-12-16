package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
)

func runTrustCLI(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := newRoot()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetArgs(args)
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

func TestTrustListAndUntrustCLI(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	canonProj, err := config.CanonicalProject(proj)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MINI_AGENT_DIR", proj)
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))

	// Empty list gives concise guidance.
	out, _, err := runTrustCLI(t, "trust", "--list")
	if err != nil {
		t.Fatalf("trust --list empty: %v", err)
	}
	if strings.TrimSpace(out) != "No trusted projects." {
		t.Fatalf("trust --list empty = %q, want %q", out, "No trusted projects.")
	}

	// Default path uses config.BaseDir() and prints canonical path.
	out, _, err = runTrustCLI(t, "trust")
	if err != nil {
		t.Fatalf("trust default: %v", err)
	}
	if !strings.Contains(out, canonProj) {
		t.Fatalf("trust default output = %q, want canonical path %q", out, canonProj)
	}

	// Symlink path resolves to canonical path and is listed once.
	link := filepath.Join(t.TempDir(), "proj-link")
	if err := os.Symlink(proj, link); err == nil {
		out, _, err = runTrustCLI(t, "trust", link)
		if err != nil {
			t.Fatalf("trust symlink: %v", err)
		}
		if !strings.Contains(out, canonProj) {
			t.Fatalf("trust symlink output = %q, want canonical path %q", out, canonProj)
		}
	}

	out, _, err = runTrustCLI(t, "trust", "--list")
	if err != nil {
		t.Fatalf("trust --list: %v", err)
	}
	if lines := strings.Fields(strings.TrimSpace(out)); len(lines) != 1 || lines[0] != canonProj {
		t.Fatalf("trust --list = %q, want single canonical entry %q", out, canonProj)
	}

	// Untrust default path removes it cleanly.
	out, _, err = runTrustCLI(t, "untrust")
	if err != nil {
		t.Fatalf("untrust default: %v", err)
	}
	if !strings.Contains(out, canonProj) {
		t.Fatalf("untrust output = %q, want %q", out, canonProj)
	}

	out, _, err = runTrustCLI(t, "trust", "--list")
	if err != nil {
		t.Fatalf("trust --list after untrust: %v", err)
	}
	if strings.TrimSpace(out) != "No trusted projects." {
		t.Fatalf("trust --list after untrust = %q, want empty message", out)
	}
}

func TestTrustCLIUsageErrors(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MINICODE_TRUST_STORE", filepath.Join(home, "trust.json"))

	_, _, err := runTrustCLI(t, "trust", "--list", home)
	if err == nil || cliExitCode(err) != 2 {
		t.Fatalf("trust --list with path arg = %v, want exit 2", err)
	}

	_, _, err = runTrustCLI(t, "trust", filepath.Join(home, "does-not-exist"))
	if err == nil {
		t.Fatal("trust non-existent path must fail")
	}

	file := filepath.Join(home, "not-a-dir.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = runTrustCLI(t, "untrust", file)
	if err == nil {
		t.Fatal("untrust non-directory path must fail")
	}
}
