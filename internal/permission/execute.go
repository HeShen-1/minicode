package permission

import (
	"fmt"
	"path/filepath"
	"strings"
)

// decideExecute 命令类决策,顺序即优先级(#14 决议 + CC deny>ask>allow 语义):
//  1. deny_commands(整条 + 逐段):命中即拒——deny 压过一切,窄 allow 钻不进宽 deny
//  2. 切分失败:整条降级为问(fail-safe,codex execpolicy 哲学)
//  3. 档位逻辑:default 安全子集外逐问 / work 全段白名单才自动 / plan 全段只读才自动其余拒 / yolo 全自动
//
// 拼接命令按 Split 切段逐段判定;work 档任一段不匹配或带重定向 → 整条问。
func decideExecute(mode Mode, rules Rules, req Request) (Decision, string) {
	// 1) deny 规则最先:整条前缀 + 逐段都查,任何一处命中即拒
	if rule, hit := matchDeny(rules.DenyCommands, req.Command); hit {
		return Deny, fmt.Sprintf("命令命中 deny_commands 规则 %q", rule)
	}
	if req.MCP {
		if mode == ModePlan {
			return Deny, "plan 档禁止 MCP 执行"
		}
		if !req.Trusted {
			return Ask, "MCP 服务器未受信任，必须逐次批准"
		}
		return Allow, "[mcp].allow 白名单放行"
	}
	segs, splitErr := Split(req.Command)
	if splitErr == nil {
		for _, seg := range segs {
			if rule, hit := matchDeny(rules.DenyCommands, seg.Text); hit {
				return Deny, fmt.Sprintf("命令段 %q 命中 deny_commands 规则 %q", seg.Text, rule)
			}
		}
	}
	// 2) 切分失败 → 整条问(fail-safe)。Split 报错时段列表恒为空,但这里
	//    先查 splitErr 再查空段:切不动 ≠ 空命令,审计与确认行的原因必须
	//    说真话(#28 的拒绝原因分布要统计得到"切分失败"这一类)。
	if splitErr != nil {
		return Ask, fmt.Sprintf("命令切分失败(%v),整条降级为人工确认", splitErr)
	}
	if len(segs) == 0 {
		return Ask, "空命令,降级为人工确认"
	}

	// 2) 危险黑名单:整条 + 逐段 + 管道链跨段都查;命中 → 恒问,
	//    白名单与 yolo 都豁免不了(#14 故事 9:"恒问"是硬约束)
	if what, hit := blacklistHit(req.Command, segs); hit {
		return Ask, fmt.Sprintf("危险命令黑名单: %s,必须人工确认(任何档位与规则都豁免不了)", what)
	}
	// 3) 档位逻辑
	switch mode {
	case ModeWork:
		// 白名单:全段命中且无重定向才自动;任一段不匹配或带重定向 → 问
		for _, seg := range segs {
			if seg.Redirect {
				return Ask, fmt.Sprintf("段 %q 带重定向,自动放行降级为人工确认(fail-safe)", seg.Text)
			}
			if _, ok := matchCommandRule(rules.AllowCommands, seg.Text); !ok {
				return Ask, fmt.Sprintf("段 %q 不在 allow_commands,降级为人工确认", seg.Text)
			}
		}
		return Allow, "全部命令段命中 allow_commands,自动放行"
	case ModePlan:
		// 只读:全段可证明只读才自动,否则直接拒(plan 档"一切写直接拒")
		for _, seg := range segs {
			if blocked := readOnlyBlocked(seg); blocked != "" {
				return Deny, fmt.Sprintf("plan 档只读:段 %q %s", seg.Text, blocked)
			}
		}
		return Allow, "全部命令段只读,自动放行"
	case ModeYolo:
		return Allow, "yolo 档全自动(危险黑名单命令仍会拦)"
	case ModeDefault:
		if defaultReadOnly(req.Command) {
			return Allow, "default 档安全只读命令"
		}
	}

	return Ask, "命令默认逐条确认(default 档)"
}

// DenyMatch 报告命令是否命中 deny_commands 规则(词边界前缀)。供用户主动
// 发起的 ! shell 模式做纵深防御:不问权限,但 deny 规则照拒。
func DenyMatch(rules Rules, command string) (string, bool) {
	return matchDeny(rules.DenyCommands, command)
}

// deny 与授权归一必须使用一致的分词口径，否则多空格、制表符或引号
// 能绕过精确拒绝后再命中更宽的子命令授权。保守归一只用于拒绝，不扩大放行。
func matchDeny(rules []string, command string) (string, bool) {
	if len(rules) == 0 {
		return "", false
	}
	if rule, ok := matchCommandRule(rules, command); ok {
		return rule, true
	}
	fields := commandWords(command)
	if len(fields) == 0 {
		return "", false
	}
	// 保留指定可执行路径的规则，再试基名；归一结果绝不用于 allow_commands。
	binary := fields[0]
	base := filepath.Base(binary)
	args := fields[1:]
	match := func(words []string) (string, bool) {
		suffix := " " + strings.Join(words, " ")
		if binary != base {
			if rule, ok := matchCommandRule(rules, binary+suffix); ok {
				return rule, true
			}
		}
		return matchCommandRule(rules, base+suffix)
	}
	if rule, hit := match(args); hit {
		return rule, true
	}
	if base == "git" {
		if sub := gitArgs(fields); len(sub) > 0 && len(sub) < len(args) {
			return match(sub)
		}
	}
	return "", false
}

// matchCommandRule 前缀规则匹配(词边界):命令(段)等于规则,或以规则+空白开头。
// 词边界防 "ls" 规则误中 "lsblk";返回命中的规则便于报错定位。
func matchCommandRule(ruleList []string, text string) (string, bool) {
	t := strings.TrimSpace(text)
	for _, r := range ruleList {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if t == r || strings.HasPrefix(t, r+" ") || strings.HasPrefix(t, r+"\t") {
			return r, true
		}
	}
	return "", false
}

// 只收录固定形式。不把任意路径、shell 展开、git 外部驱动或工具扩展参数放入自动授权。
func defaultReadOnly(command string) bool {
	switch strings.Trim(command, " \t") {
	case "pwd", "ls", "ls -l", "ls -a", "ls -la", "ls -al", "find .", "find . -type f", "find . -type d", "rg --files":
		return true
	}
	return false
}
