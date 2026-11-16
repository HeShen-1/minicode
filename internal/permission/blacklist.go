package permission

import (
	"fmt"
	"strings"
)

// blacklistHit 报告整条命令是否命中内置危险黑名单(整条 + 逐段 + 管道链跨段)。
// 命中 → 恒问:白名单、yolo、人工 grant 都豁免不了(#14 故事 9)。
func blacklistHit(command string, segs []Segment) (string, bool) {
	if what, hit := matchBlacklist(command); hit {
		return what, true
	}
	for _, seg := range segs {
		if what, hit := matchBlacklist(seg.Text); hit {
			return fmt.Sprintf("%s(段 %q)", what, seg.Text), true
		}
	}
	// curl…| sh:同一条管道链里,任何上游段是 curl/wget、下游段是 shell
	for i := 1; i < len(segs); i++ {
		if segs[i].Join != "|" || !pipeShell(segs[i].Text) {
			continue
		}
		for j := i - 1; j >= 0; j-- {
			if pipeFetch(segs[j].Text) {
				return fmt.Sprintf("%q 经管道送入 shell", segs[j].Text), true
			}
			if segs[i].Join != "|" || segs[j].Join != "|" {
				break
			}
		}
	}
	return "", false
}

// matchBlacklist 匹配单条命令(或命令段)是否命中内置危险黑名单。
// rm 按旗标判定(递归/强制旗标 → 拦),其余按首 token 词边界前缀;
// "--" 之后一律当文件名,不再看旗标。
func matchBlacklist(text string) (string, bool) {
	fields := strings.Fields(text)
	// 前导 VAR=value 环境赋值剥掉:FOO=1 sudo x 同样要拦
	for len(fields) > 0 && isEnvAssign(fields[0]) {
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return "", false
	}
	switch {
	case fields[0] == "rm":
		// rm 递归/强制旗标(rm -f*):旗标簇 -rf/-fr 及长旗标都算
		for _, f := range fields[1:] {
			if f == "--" {
				break // -- 之后一律文件名
			}
			if isFlagToken(f) && (strings.ContainsAny(f, "fr") || f == "--force" || f == "--recursive") {
				return "rm 带递归/强制旗标", true
			}
			if !isFlagToken(f) {
				break // 第一个非旗标参数后,后续旗标是路径的一部分,不再解析
			}
		}
	case fields[0] == "sudo":
		return "sudo 提权", true
	case fields[0] == "dd":
		return "dd 裸写设备/磁盘", true
	case strings.HasPrefix(fields[0], "mkfs"):
		return "mkfs 格式化文件系统", true
	case fields[0] == "git" && len(fields) > 1 && fields[1] == "push" && pushForceFlag(fields[2:]):
		return "git push --force 强推", true
	}
	return "", false
}

// pipeFetch 报告管道链上游是否下载类命令(curl/wget)。
func pipeFetch(text string) bool {
	fields := strings.Fields(text)
	fields = stripEnvAssigns(fields)
	return len(fields) > 0 && (fields[0] == "curl" || fields[0] == "wget")
}

// pipeShell 报告管道链下游是否 shell 解释器(sh/bash/zsh/dash/ash/ksh)。
func pipeShell(text string) bool {
	fields := stripEnvAssigns(strings.Fields(text))
	return len(fields) > 0 && shellInterpreter[fields[0]]
}

// shellInterpreter 管道下游按 shell 对待的解释器集合。
var shellInterpreter = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ash": true, "ksh": true,
}

// stripEnvAssigns 剥掉字段序列的前导 VAR=value 环境赋值。
func stripEnvAssigns(fields []string) []string {
	for len(fields) > 0 && isEnvAssign(fields[0]) {
		fields = fields[1:]
	}
	return fields
}

// isEnvAssign 报告 token 是否形如 VAR=value 的环境赋值(VAR 是合法 shell 标识符)。
func isEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		switch {
		case c == '_':
		case i == 0 && c >= 'a' && c <= 'z', i == 0 && c >= 'A' && c <= 'Z':
		case i > 0 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || isDigit(c)):
		default:
			return false
		}
	}
	return true
}

// isFlagToken 报告 token 是否旗标:以 - 开头且长度大于 1(-- 与其后的内容由调用方处理)。
func isFlagToken(tok string) bool {
	return len(tok) > 1 && tok[0] == '-'
}
func pushForceFlag(rest []string) bool {
	for _, f := range rest {
		if f == "--" {
			return false
		}
		if strings.HasPrefix(f, "--force") || f == "-f" {
			return true
		}
	}
	return false
}
