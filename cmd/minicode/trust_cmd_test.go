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

func runTrustSubprocess(t *testing.T, cwd string, extraEnv []string, args ...string) (string, string, int) {
	t.Helper()
	const child = "MINICODE_TEST_TRUST_CLI"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmdArgs := append([]string{"-test.run=^TestTrustSubprocessHelper$", "--"}, args...)
	cmd := exec.CommandContext(ctx, os.Args[0], cmdArgs...)
	cmd.Dir = cwd
	cmd.Env = append(slices.Clone(os.Environ()), append(extraEnv, child+"=1")...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("trust subprocess error: %v", err)
	}
	return stdout.String(), stderr.String(), exit.ExitCode()
}

func TestTrustSubprocessHelper(t *testing.T) {
	if os.Getenv("MINICODE_TEST_TRUST_CLI") == "" {
		return
	}
	first := slices.Index(os.Args, "--") + 1
	os.Args = append(os.Args[:1], os.Args[first:]...)
	main()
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

	out, _, err := runTrustCLI(t, "trust", "--list")
	if err != nil {
		t.Fatalf("trust --list empty: %v", err)
	}
	if strings.TrimSpace(out) != "No trusted projects." {
		t.Fatalf("trust --list empty = %q, want %q", out, "No trusted projects.")
	}

	out, _, err = runTrustCLI(t, "trust")
	if err != nil {
		t.Fatalf("trust default: %v", err)
	}
	if !strings.Contains(out, canonProj) {
		t.Fatalf("trust default output = %q, want canonical path %q", out, canonProj)
	}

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

func TestTrustSymlinkParentResolutionCLI(t *testing.T) {
	home := t.TempDir()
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
	if err := os.Symlink(childB, filepath.Join(dirA, "sym")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	canonA, err := config.CanonicalProject(dirA)
	if err != nil {
		t.Fatal(err)
	}
	canonB, err := config.CanonicalProject(dirB)
	if err != nil {
		t.Fatal(err)
	}

	storePath := filepath.Join(home, "trust.json")
	env := []string{
		"HOME=" + home, "USERPROFILE=" + home,
		"MINI_AGENT_DIR=", "MINICODE_TRUST_STORE=" + storePath,
	}
	stdout, stderr, code := runTrustSubprocess(t, dirA, env, "trust", "sym/..")
	if code != 0 || !strings.Contains(stdout, canonB) {
		t.Fatalf("trust sym/.. failed: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	store := config.TrustStore{Path: storePath}
	projects, err := store.Projects()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(projects, []string{canonB}) || slices.Contains(projects, canonA) {
		t.Fatalf("trusted projects = %v, want only %q (and NOT A=%q)", projects, canonB, canonA)
	}
}

func TestTrustAndUntrustExitCodes(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	storePath := filepath.Join(home, "trust.json")
	file := filepath.Join(home, "not-a-dir.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := config.TrustStore{Path: storePath}
	if err := store.Set(proj, true); err != nil {
		t.Fatal(err)
	}
	canonProj, err := config.CanonicalProject(proj)
	if err != nil {
		t.Fatal(err)
	}

	env := []string{
		"HOME=" + home, "USERPROFILE=" + home,
		"MINI_AGENT_DIR=" + proj, "MINICODE_TRUST_STORE=" + storePath,
	}

	cases := []struct {
		name string
		args []string
		code int
	}{
		{"trust empty string", []string{"trust", ""}, 2},
		{"trust whitespace", []string{"trust", "   "}, 2},
		{"untrust empty string", []string{"untrust", ""}, 2},
		{"trust extra args", []string{"trust", proj, proj}, 2},
		{"untrust extra args", []string{"untrust", proj, proj}, 2},
		{"trust list with arg", []string{"trust", "--list", proj}, 2},
		{"trust missing path", []string{"trust", filepath.Join(home, "missing")}, 2},
		{"untrust missing path", []string{"untrust", filepath.Join(home, "missing")}, 2},
		{"trust regular file", []string{"trust", file}, 2},
		{"untrust regular file", []string{"untrust", file}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runTrustSubprocess(t, proj, env, tc.args...)
			if code != tc.code || stdout != "" || stderr == "" {
				t.Fatalf("args=%v got code=%d stdout=%q stderr=%q, want code=%d", tc.args, code, stdout, stderr, tc.code)
			}
		})
	}

	// Ensure none of the failing invocations mutated the existing trust store.
	projects, err := store.Projects()
	if err != nil || !slices.Equal(projects, []string{canonProj}) {
		t.Fatalf("trust store mutated on usage errors: %v, %v", projects, err)
	}

	// Trust-store I/O/permission error remains exit code 1.
	badStore := filepath.Join(home, "bad_trust.json")
	if err := os.WriteFile(badStore, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	badEnv := []string{
		"HOME=" + home, "USERPROFILE=" + home,
		"MINI_AGENT_DIR=" + proj, "MINICODE_TRUST_STORE=" + badStore,
	}
	_, stderr, code := runTrustSubprocess(t, proj, badEnv, "trust", "--list")
	if code != 1 || stderr == "" {
		t.Fatalf("corrupt trust store got code=%d stderr=%q, want code 1", code, stderr)
	}
}

func TestTrustDisplayEscapesControlChars(t *testing.T) {
	home := t.TempDir()
	evilDir := filepath.Join(home, "evil\x1b[31m\ndir")
	if err := os.MkdirAll(evilDir, 0o700); err != nil {
		t.Skipf("filesystem rejected control chars in dir name: %v", err)
	}
	storePath := filepath.Join(home, "trust.json")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MINICODE_TRUST_STORE", storePath)

	out, _, err := runTrustCLI(t, "trust", evilDir)
	if err != nil {
		t.Fatalf("trust evilDir: %v", err)
	}
	if strings.Contains(out, "\x1b") || strings.Count(out, "\n") != 1 {
		t.Fatalf("trust output leaked raw control char or extra newline: %q", out)
	}
	if !strings.Contains(out, `\x1b`) || !strings.Contains(out, `\n`) {
		t.Fatalf("trust output did not escape control chars: %q", out)
	}

	listOut, _, err := runTrustCLI(t, "trust", "--list")
	if err != nil {
		t.Fatalf("trust --list: %v", err)
	}
	if strings.Contains(listOut, "\x1b") || strings.Count(listOut, "\n") != 1 {
		t.Fatalf("trust --list leaked raw control char or extra newline: %q", listOut)
	}

	// Stored JSON keeps the exact untouched canonical path.
	raw, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}
	var stored []string
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	canonEvil, err := config.CanonicalProject(evilDir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stored, []string{canonEvil}) {
		t.Fatalf("stored canonical path = %q, want %q", stored, canonEvil)
	}

	untrustOut, _, err := runTrustCLI(t, "untrust", evilDir)
	if err != nil {
		t.Fatalf("untrust evilDir: %v", err)
	}
	if strings.Contains(untrustOut, "\x1b") || strings.Count(untrustOut, "\n") != 1 {
		t.Fatalf("untrust output leaked raw control char or extra newline: %q", untrustOut)
	}
}

func TestTrustErrorStderrQuotesControlChars(t *testing.T) {
	home := t.TempDir()
	storePath := filepath.Join(home, "trust.json")
	evilFile := filepath.Join(home, "bad\x1b[31m\nfile.txt")
	if err := os.WriteFile(evilFile, []byte("x"), 0o600); err != nil {
		t.Skipf("filesystem rejected control chars in file name: %v", err)
	}
	missingEvil := filepath.Join(home, "missing\x1b[31m\ndir")
	env := []string{
		"HOME=" + home, "USERPROFILE=" + home,
		"MINI_AGENT_DIR=" + home, "MINICODE_TRUST_STORE=" + storePath,
	}

	for _, args := range [][]string{
		{"trust", missingEvil},
		{"untrust", missingEvil},
		{"trust", evilFile},
		{"untrust", evilFile},
	} {
		stdout, stderr, code := runTrustSubprocess(t, home, env, args...)
		if code != 2 || stdout != "" {
			t.Fatalf("args=%v got code=%d stdout=%q stderr=%q, want exit 2", args, code, stdout, stderr)
		}
		if strings.Contains(stderr, "\x1b") || strings.Count(stderr, "\n") != 1 {
			t.Fatalf("args=%v stderr leaked raw ESC or extra newline: %q", args, stderr)
		}
	}
}
