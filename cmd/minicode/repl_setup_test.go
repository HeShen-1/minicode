package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/permission"
)

// #109：旧配置的迁移提示属于管道 stderr 的历史字节，次数随主题旗标变化。
func TestReplPipeLegacyConfigNoticeBytes(t *testing.T) {
	const child = "MINICODE_TEST_LEGACY_REPL"
	if selection := os.Getenv(child); selection != "" {
		flag := ""
		if selection == "plain" {
			flag = "plain"
		}
		if err := repl(permission.ModeDefault, "", flag); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".mini-agent.toml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	const notice = "提示: 检测到旧配置 .mini-agent.toml,minicode 将沿用;建议改名为 .minicode.toml\n"
	for _, tc := range []struct {
		selection string
		notices   int
	}{{"default", 15}, {"plain", 13}} {
		t.Run(tc.selection, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestReplPipeLegacyConfigNoticeBytes$")
			cmd.Env = []string{child + "=" + tc.selection, "PATH=" + os.Getenv("PATH"),
				"HOME=" + dir, "MINI_AGENT_DIR=" + dir, "ANTHROPIC_AUTH_TOKEN=test-dummy",
				"ANTHROPIC_BASE_URL=http://127.0.0.1:1"}
			cmd.Stdin = strings.NewReader("exit\n")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if out, err := cmd.Output(); err != nil {
				t.Fatalf("管道启动失败: %v\nstdout: %s\nstderr: %s", err, out, stderr.String())
			}
			if got := stderr.String(); got != strings.Repeat(notice, tc.notices) {
				t.Fatalf("迁移提示应逐字节匹配 %d 条: 实得 %d 条，共 %d 字节", tc.notices, strings.Count(got, notice), len(got))
			}
		})
	}
}

// repl_setup.go 的装配失败路径曾经 panic:命名返回值被 `return nil, err`
// 抹掉后 defer 对 nil 调 close(),非法主题名等配置错误被吞成 SIGSEGV。
// setupOrCleanup 把这个模式收口:失败时先清理半成品,再对外返回 nil。
func TestSetupOrCleanupRunsCleanupOnFailure(t *testing.T) {
	boom := errors.New("主题配置: 主题 \"dark\" 不存在")
	var cleaned *int
	marker := 7
	got, err := setupOrCleanup(func() (*int, error) {
		return &marker, boom
	}, func(fe *int) { cleaned = fe })
	if !errors.Is(err, boom) {
		t.Fatalf("错误应原样透传, got %v", err)
	}
	if got != nil {
		t.Fatalf("失败时对外必须返回 nil 句柄, got %v", got)
	}
	if cleaned != &marker {
		t.Fatalf("失败时应对半成品执行清理, got %v", cleaned)
	}
}

func TestSetupOrCleanupSuccessKeepsHandle(t *testing.T) {
	marker := 7
	cleaned := false
	got, err := setupOrCleanup(func() (*int, error) { return &marker, nil }, func(*int) { cleaned = true })
	if err != nil || got != &marker {
		t.Fatalf("成功应原样返回句柄, got %v, %v", got, err)
	}
	if cleaned {
		t.Fatalf("成功路径不应执行清理(责任移交调用方)")
	}
}
