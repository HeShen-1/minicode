package permission

import (
	"fmt"
	"strings"
)

// decideExecute 命令类决策,顺序即优先级(#14 决议 + CC deny>ask>allow 语义):
//  1. deny_commands(整条 + 逐段):命中即拒——deny 压过一切,窄 allow 钻不进宽 deny
//  2. 切分失败:整条降级为问(fail-safe,codex execpolicy 哲学)
//  3. 档位逻辑:default 逐问 / work 全段白名单才自动 / plan 全段只读才自动其余拒 / yolo 全自动
//
// 拼接命令按 Split 切段逐段判定;work 档任一段不匹配或带重定向 → 整条问。
func decideExecute(mode Mode, rules Rules, req Request) (Decision, string) {
	// 1) deny 规则最先:整条前缀 + 逐段都查,任何一处命中即拒
	if rule, hit := matchCommandRule(rules.DenyCommands, req.Command); hit {
		return Deny, fmt.Sprintf("命令命中 deny_commands 规则 %q", rule)
	}
	segs, splitErr := Split(req.Command)
	if splitErr == nil {
		for _, seg := range segs {
			if rule, hit := matchCommandRule(rules.DenyCommands, seg.Text); hit {
				return Deny, fmt.Sprintf("命令段 %q 命中 deny_commands 规则 %q", seg.Text, rule)
			}
		}
	}
	// 2) 危险黑名单:整条 + 逐段 + 管道链跨段都查;命中 → 恒问,
	//    白名单与 yolo 都豁免不了(#14 故事 9:"恒问"是硬约束)
	if what, hit := blacklistHit(req.Command, segs); hit {
		return Ask, fmt.Sprintf("危险命令黑名单: %s,必须人工确认(任何档位与规则都豁免不了)", what)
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
	default: // ModeDefault 及未知档位:逐问
		return Ask, "命令默认逐条确认(default 档)"
	}
}

// DenyMatch 报告命令是否命中 deny_commands 规则(词边界前缀)。供用户主动
// 发起的 ! shell 模式做纵深防御:不问权限,但 deny 规则照拒。
func DenyMatch(rules Rules, command string) (string, bool) {
	return matchCommandRule(rules.DenyCommands, command)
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
		if t == r || strings.HasPrefix(t, r+" ") {
			return r, true
		}
	}
	return "", false
}
