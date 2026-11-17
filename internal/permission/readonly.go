package permission

import "strings"

// readOnlyPrefixes 是 plan 档的只读命令前缀白名单:保守列举,宁可错拒不可错放。
// 不列 sed/awk/xargs(可写盘/可执行);find 的执行/落盘/删除后门与
// git branch 的强删分支由 readOnlyBlocked 单独防(前缀放行 ≠ 旗标放行)。
var readOnlyPrefixes = []string{
	"ls", "pwd", "readlink", "realpath", "stat", "du", "df",
	"env", "printenv", "date", "whoami", "which", "wc", "tree",
	"cat", "head", "tail", "grep", "rg", "find", "echo",
	"git status", "git log", "git diff", "git show", "git branch",
}

// readOnlyBlocked 报告一段命令为何不配只读资格(空串 = 只读没问题):
//   - 带文件重定向 → 可能落盘
//   - find 的 -exec/-ok/-delete/-fprint 家族 → 会执行命令或写删文件
//   - git branch 的强删分支(-D / --delete --force)→ 破坏性写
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
			case "-exec", "-execdir", "-ok", "-okdir", "-delete",
				"-fprint", "-fprintf", "-fls":
				return "find -exec/-delete/-fprint 会执行命令或写删文件"
			}
		}
	}
	if fields[0] == "git" {
		if why := gitBranchForceDelete(fields[1:]); why != "" {
			return why
		}
	}
	if _, ok := matchCommandRule(readOnlyPrefixes, seg.Text); !ok {
		return "不在只读白名单"
	}
	return ""
}

// gitBranchForceDelete 报告 git branch 参数里是否带强制删除(-D,或
// --delete 与 --force 任意顺序组合):白名单放 "git branch" 进来是给
// -a / --show-current 一类探查用的,强删分支是破坏性写,plan 档必须拒
// (词边界前缀放行的是命令名,不是它的删除旗标;Review #1)。
func gitBranchForceDelete(rest []string) string {
	if len(rest) == 0 || rest[0] != "branch" {
		return ""
	}
	del, force := false, false
	for _, f := range rest[1:] {
		if f == "--" {
			return "" // -- 之后一律分支名,不再看旗标
		}
		switch f {
		case "-D":
			return "git branch -D 强删分支是破坏性写"
		case "-d", "--delete":
			del = true
		case "-f", "--force":
			force = true
		}
		if del && force {
			return "git branch --delete --force 强删分支是破坏性写"
		}
	}
	return ""
}
