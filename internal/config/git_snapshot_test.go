package config

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeSystemPromptGitSnapshot(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git unavailable")
	}
	base := t.TempDir()
	cfg := RuntimeConfig{Base: base, Agent: AgentSpec{ProjectInstructions: true, InstructionsBudget: 400}}
	writeConfigFixture(t, filepath.Join(base, "AGENTS.md"), strings.Repeat("注", 400)+" OMITTED_INSTRUCTIONS_TAIL")
	before, sources, err := cfg.SystemPromptContext(t.Context(), false)
	if err != nil || len(sources) != 1 || strings.Contains(before, "Git status") {
		t.Fatalf("non-Git workspace: sources=%v, err=%v", sources, err)
	}
	cmd := exec.Command(git, "init", "-b", "snapshot-branch")
	cmd.Dir = base
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	for i := range 60 {
		name := fmt.Sprintf("untracked-%02d-%s.txt", i, strings.Repeat("x", 90))
		if err := os.WriteFile(filepath.Join(base, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prompt, sources, err := cfg.SystemPromptContext(t.Context(), false)
	if err != nil || len(sources) != 2 || sources[1] != GitStatusSource || !strings.Contains(prompt, "已截断") ||
		strings.Contains(prompt, "OMITTED_INSTRUCTIONS_TAIL") {
		t.Fatalf("unexpected context sources or untrusted instruction budget: %v, %v", sources, err)
	}
	status := strings.TrimPrefix(prompt, before+"\n\n## Workspace Git status (working-tree data)\n")
	if len(status) > 2048 || strings.Count(status, "\n") > 19 || !strings.Contains(status, "snapshot-branch") ||
		!strings.Contains(status, "untracked-00") || !strings.Contains(status, "Git status truncated") {
		t.Fatalf("incorrect bounded git snapshot (%d bytes): %q", len(status), status)
	}
}
