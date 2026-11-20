package main

import (
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/permission"
)

// ! / !! 解析(#44B)。
func TestParseShellLine(t *testing.T) {
	if cmd, ok, rep := parseShellLine("!ls -la", ""); !ok || cmd != "ls -la" || rep {
		t.Fatalf("! 命令, got %q ok=%v rep=%v", cmd, ok, rep)
	}
	if cmd, ok, rep := parseShellLine("!!", "git status"); !ok || cmd != "git status" || !rep {
		t.Fatalf("!! 重放, got %q ok=%v rep=%v", cmd, ok, rep)
	}
	if _, ok, _ := parseShellLine("普通问题", ""); ok {
		t.Fatal("普通文本不是 shell 行")
	}
	if cmd, ok, _ := parseShellLine("!", ""); !ok || cmd != "" {
		t.Fatalf("空 ! 仍是 shell 行(空命令), got %q ok=%v", cmd, ok)
	}
}

// deny_commands 纵深防御:用户主动发起也不问,但命中 deny 直接拒(#44B)。
func TestRunShellCommandDeny(t *testing.T) {
	rules := permission.Rules{DenyCommands: []string{"git push"}}
	res := runShellCommand("git push origin main", "/tmp", rules)
	if res.Denied == "" || strings.Contains(res.Output, "exit") {
		t.Fatalf("命中 deny 应拒且不执行, got %+v", res)
	}
	if !strings.Contains(formatShellResult(res), "拒绝") {
		t.Fatalf("拒绝展示, got %q", formatShellResult(res))
	}

	res = runShellCommand("echo hello", "/tmp", rules)
	if res.Denied != "" || res.Exit != 0 || !strings.Contains(res.Output, "hello") {
		t.Fatalf("放行命令, got %+v", res)
	}
	if !strings.Contains(formatShellResult(res), "→ exit 0") {
		t.Fatalf("退出码展示, got %q", formatShellResult(res))
	}
}

// 输出截断(同工具明细 30 行,#44B)。
func TestTruncateShellOutput(t *testing.T) {
	long := strings.Join(make([]string, 50), "x\n")
	got := truncateShellOutput(long)
	if !strings.Contains(got, "已截断") || strings.Count(got, "\n") > toolDetailMaxLines {
		t.Fatalf("应截断到 30 行, got %d 行", strings.Count(got, "\n"))
	}
}

// 失败命令退出码(#44B)。
func TestShellExitCode(t *testing.T) {
	res := runShellCommand("exit 7", "/tmp", permission.Rules{})
	if res.Exit != 7 {
		t.Fatalf("exit code, got %+v", res)
	}
}
