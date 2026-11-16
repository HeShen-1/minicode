package permission

import "strings"

// readOnlyPrefixes 是 plan 档的只读命令前缀白名单:保守列举,宁可错拒不可错放。
// 不列 sed/awk/xargs(可写盘/可执行);find 的执行/落盘后门由 readOnlyBlocked 单独防。
var readOnlyPrefixes = []string{
	"ls", "pwd", "readlink", "realpath", "stat", "du", "df",
	"env", "printenv", "date", "whoami", "which", "wc", "tree",
	"cat", "head", "tail", "grep", "rg", "find", "echo",
	"git status", "git log", "git diff", "git show", "git branch",
}

// readOnlyBlocked 报告一段命令为何不配只读资格(空串 = 只读没问题):
//   - 带文件重定向 → 可能落盘
//   - find 的 -exec/-ok/-fprint 家族 → 会执行命令或写文件
//   - 前缀不在只读白名单
func readOnlyBlocked(seg Segment) string {
	if seg.Redirect {
		return "带文件重定向,可能写盘"
	}
	fields := strings.Fields(seg.Text)
	if len(fields) == 0 {
		return "空段"
	}
	if fields[0] == "find" {
		for _, f := range fields[1:] {
			switch f {
			case "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fls":
				return "find -exec/-fprint 会执行命令或写文件"
			}
		}
	}
	if _, ok := matchCommandRule(readOnlyPrefixes, seg.Text); !ok {
		return "不在只读白名单"
	}
	return ""
}
