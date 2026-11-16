package permission

// matchProtect 报告写入路径是否命中禁写 glob;返回命中的规则便于报错定位。
// 切片 2 实现完整 glob 语义,当前占位:恒不命中。
func matchProtect(patterns []string, rel, abs string) (string, bool) {
	return "", false
}
