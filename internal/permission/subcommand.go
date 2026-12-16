package permission

import (
	"strings"
	"unicode/utf8"
)

// subcommandTools 是「工具 + 子命令」形态的命令的内置默认归一表:授权身份
// 取前两个词(git commit -m x → git commit),而非整条命令原文。
// 可被 [permissions].grant_scope_tools 完整覆盖(见 grantScopeFor)。
//
// 为什么(权限问题2 方案 B):grantKey 以前用命令全文,`git commit -m "a"` 与
// `git commit -m "b"` 是两个身份,选「总是同意」后每条不同参数的命令都重问。
// git/gh/go 这类工具的子命令才是风险边界(commit 与 push、test 与 env),
// 参数不是——按子命令归一后「总是」才名副其实。
//
// rm/cp/mv 这类参数即风险的命令不在此表:仍按整条命令授权。
// sudo/env/sh 这类「换执行主体」的包装器也不在表内,避免 git commit 身份
// 被 `sudo git commit` 继承。
var subcommandTools = map[string]bool{
	"git": true, "gh": true, "go": true, "docker": true,
	"npm": true, "pnpm": true, "yarn": true, "cargo": true,
	"kubectl": true, "pip": true, "pip3": true,
}

// grantScope 用内置默认表归一(等价于 grantScopeFor(nil, command))。
func grantScope(command string) string {
	return grantScopeFor(nil, command)
}

// grantScopeFor 返回命令的授权身份(会话 grant 与持久化规则共用,两者必须
// 同一归一,否则 a 之后 work 档靠配置放行、default 档却仍重问)。
// tools 非空时作为归一表(完整替换默认表),nil/空 = 内置默认表。
//   - 命中归一表且第二个词不是旗标 → "工具 子命令"
//   - 其余(含切分失败、非表内工具、子命令位是旗标)→ 原文不变
//
// 多段或无法可靠解析时，不用首段代表整条命令。
func grantScopeFor(tools []string, command string) string {
	table := subcommandTools
	if len(tools) > 0 {
		table = make(map[string]bool, len(tools))
		for _, t := range tools {
			table[t] = true
		}
	}
	segs, err := Split(command)
	if err != nil || !simpleCommand(command, segs) {
		return command
	}
	fields := strings.Fields(segs[0].Text)
	if len(fields) < 2 || !table[fields[0]] {
		return command
	}
	if strings.HasPrefix(fields[1], "-") {
		return command // `git -c x commit`:全局旗标在前,身份退回整条(fail-safe)
	}
	return fields[0] + " " + fields[1]
}

// Split 会略过空段、注释和部分展开。记忆权限只接受能确定为单条命令的子集。
func simpleCommand(cmd string, segs []Segment) bool {
	if !utf8.ValidString(cmd) || len(segs) != 1 || segs[0].Redirect || segs[0].Join != "" {
		return false
	}
	head := strings.Fields(segs[0].Text)[0]
	switch head {
	case "if", "then", "else", "elif", "fi", "for", "while", "until", "do", "done", "case", "esac", "in", "!", "function", "select", "time":
		return false
	}
	return !strings.ContainsAny(cmd, ";&|<>$\x60(){}\\\n\r\x00#") && !strings.Contains(head, "=")
}

func canRemember(req Request) bool {
	if req.MCP || req.Action != ActionExecute {
		return false
	}
	segs, err := Split(req.Command)
	if err != nil || !simpleCommand(req.Command, segs) {
		return false
	}
	_, hit := blacklistHit(req.Command, segs)
	return !hit
}
