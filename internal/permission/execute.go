package permission

// decideExecute 命令类决策:deny 规则 > 黑名单 > 档位逻辑。
// 切片 4/5 逐档实现,当前占位:一律问(fail-safe)。
func decideExecute(mode Mode, rules Rules, req Request) (Decision, string) {
	return Ask, "命令默认逐条确认"
}
