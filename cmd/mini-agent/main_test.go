package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/sessions"
)

// sessions 子命令的输出契约:一行 = 时间 + id + 首问,新 → 旧;
// 空项目给一句指引而不是空屏。
func TestListSessionsOutput(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("MINI_AGENT_DIR", filepath.Join(root, "proj"))

	cwd := filepath.Join(root, "proj")
	dir := filepath.Join(root, ".mini-agent", "sessions", sessions.ProjectSlug(cwd))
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

// 空项目:给指引,不出错、不空屏。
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
