// shell.go — ! 会话内 shell(#44B)。空缓冲行首 ! 进入:不问权限直接执行,
// 但 deny_commands 黑名单仍拒(纵深防御),审计照发;输出进 transcript 块。
package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"

	"github.com/HeShen-1/minicode/internal/permission"
)

// shellState 记住上一条 shell 命令(!! 重放)与开关([ui].bang_shell)。
type shellState struct {
	last    string
	enabled bool
}

// parseShellLine 解析 ! 行(#44B):
//
//	!ls -la   → "ls -la", true, false
//	!!        → 上一条命令, true, true
//	普通文本   → "", false, false
func parseShellLine(text string, last string) (cmd string, isShell, repeat bool) {
	if !strings.HasPrefix(text, "!") {
		return "", false, false
	}
	if strings.HasPrefix(text, "!!") {
		return last, true, true
	}
	return strings.TrimSpace(text[1:]), true, false
}

// shellResult 一次执行的结果。Denied 非空 = 被 deny 规则拒,未执行。
type shellResult struct {
	Output  string
	Exit    int
	Denied  string
	Command string
}

// runShellCommand 在沙箱根执行 ! 命令(#44B)。deny 命中直接拒;否则 sh -c,
// 合并 stdout/stderr,输出按工具口径截断。
func runShellCommand(cmd, base string, rules permission.Rules) shellResult {
	res := shellResult{Command: cmd}
	if rule, hit := permission.DenyMatch(rules, cmd); hit {
		res.Denied = fmt.Sprintf("命令命中 deny_commands 规则 %q,已拒绝", rule)
		return res
	}
	if strings.TrimSpace(cmd) == "" {
		res.Denied = "空命令"
		return res
	}
	c := exec.Command("sh", "-c", cmd)
	c.Dir = base
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	res.Output = truncateShellOutput(out.String())
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			res.Exit = ee.ExitCode()
		} else {
			res.Exit = -1
			if res.Output != "" {
				res.Output += "\n"
			}
			res.Output += err.Error()
		}
	}
	return res
}

// truncateShellOutput 输出明细上限(同工具输出 #44B):超过 30 行截断并标注。
func truncateShellOutput(s string) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) <= toolDetailMaxLines {
		return s
	}
	return strings.Join(lines[:toolDetailMaxLines], "\n") + fmt.Sprintf("\n… [已截断,原 %d 行]", len(lines))
}

// formatShellResult 展示文本:输出 + "→ exit N"(或拒绝说明)。
func formatShellResult(res shellResult) string {
	if res.Denied != "" {
		return "! " + res.Command + "  → 拒绝: " + res.Denied
	}
	out := res.Output
	if out != "" {
		out += "\n"
	}
	return out + fmt.Sprintf("→ exit %d", res.Exit)
}
