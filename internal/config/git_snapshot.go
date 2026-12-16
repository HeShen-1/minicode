package config

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/textcut"
)

const GitStatusSource = "git status --porcelain --branch"

func gitSnapshot(ctx context.Context, base string) string {
	const limit = 2048
	ctx, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "-c", "core.fsmonitor=false",
		"status", "--porcelain=v1", "--branch", "--untracked-files=normal", "--ignore-submodules=all")
	cmd.Dir = base
	cmd.WaitDelay = 50 * time.Millisecond
	var out gitStatusBuffer
	cmd.Stdout = &out
	if cmd.Run() != nil {
		return ""
	}
	lines := strings.SplitN(strings.TrimRight(out.String(), "\n"), "\n", 21)
	if out.truncated || len(lines) > 20 {
		const notice = "\n[Git status truncated]"
		return textcut.Cut(strings.Join(lines[:min(len(lines), 19)], "\n"), limit-len(notice)) + notice
	}
	return out.String()
}

type gitStatusBuffer struct {
	strings.Builder
	truncated bool
}

func (b *gitStatusBuffer) Write(p []byte) (int, error) {
	n := min(len(p), 2048-b.Len())
	b.truncated = b.truncated || n < len(p)
	b.Builder.Write(p[:n])
	return len(p), nil
}
