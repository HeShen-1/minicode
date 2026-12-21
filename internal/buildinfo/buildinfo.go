// Package buildinfo 统一提供构建版本与平台元数据，供 CLI 版本输出与 MCP 客户端上报复用。
// 仅依赖标准库，确保核心语义包零 UI/配置耦合。
package buildinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 以下包级变量用于构建期通过 -ldflags -X 注入发布版本信息。
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// Info 描述当前二进制的版本、提交、构建时间与运行平台。
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	Date      string `json:"date"`
	GoVersion string `json:"go_version"`
	Platform  string `json:"platform"`
}

// Current 返回当前进程的构建元数据；优先使用 ldflags 注入值，否则回落至 Go 嵌入式 BuildInfo。
func Current() Info {
	bi, _ := debug.ReadBuildInfo()
	return resolve(Version, Commit, Date, bi, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

// ShortVersion 返回精简版本号，供 MCP clientInfo 与 --short 输出复用。
func ShortVersion() string {
	return Current().Version
}

// String 返回单行可读的版本摘要。
func (i Info) String() string {
	return fmt.Sprintf("minicode %s (commit %s, built %s, %s, %s)", i.Version, i.Commit, i.Date, i.GoVersion, i.Platform)
}

func resolve(ver, commit, date string, bi *debug.BuildInfo, goVer, goos, goarch string) Info {
	v := sanitizeField(ver)
	if v == "" || v == "dev" {
		mv := ""
		if bi != nil {
			mv = sanitizeField(bi.Main.Version)
		}
		if mv != "" && mv != "(devel)" {
			v = mv
		} else {
			v = "dev"
		}
	}

	var vcsRev, vcsTime string
	var vcsModified bool
	if bi != nil {
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				vcsRev = sanitizeField(s.Value)
			case "vcs.time":
				vcsTime = sanitizeField(s.Value)
			case "vcs.modified":
				vcsModified = s.Value == "true"
			}
		}
	}

	c := sanitizeField(commit)
	if c == "" {
		if vcsRev != "" {
			if len(vcsRev) > 12 {
				vcsRev = vcsRev[:12]
			}
			c = vcsRev
		} else {
			c = "none"
		}
	}
	// Go VCS stamper 检测到工作区存在修改或未跟踪文件时，确保 commit 始终保留 -dirty 标记。
	if vcsModified && c != "none" && !strings.HasSuffix(c, "-dirty") {
		c += "-dirty"
	}

	d := sanitizeField(date)
	if d == "" {
		if vcsTime != "" {
			d = vcsTime
		} else {
			d = "unknown"
		}
	}

	return Info{
		Version:   v,
		Commit:    c,
		Date:      d,
		GoVersion: sanitizeField(goVer),
		Platform:  sanitizeField(goos) + "/" + sanitizeField(goarch),
	}
}

// sanitizeField 剥离 ANSI/VT 转义序列与控制/换行/BiDi 字符，防止注入的构建元数据污染终端或破坏单行输出。
func sanitizeField(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skipEscapeSeq(s, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == 0x9b {
			i = skipCSI(s, i+size)
			continue
		}
		if r == 0x9d {
			i = skipSTTerminated(s, i+size, true)
			continue
		}
		i += size
		if isUnsafeMetaRune(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func skipEscapeSeq(s string, i int) int {
	i++ // 跳过 ESC
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[':
		return skipCSI(s, i+1)
	case ']':
		return skipSTTerminated(s, i+1, true)
	case 'P', 'X', '^', '_':
		return skipSTTerminated(s, i+1, false)
	default:
		for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
			i++
		}
		if i < len(s) && s[i] >= 0x30 && s[i] <= 0x7e {
			i++
		}
		return i
	}
}

func skipCSI(s string, i int) int {
	for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f {
		i++
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}

func skipSTTerminated(s string, i int, allowBEL bool) int {
	for i < len(s) {
		if allowBEL && s[i] == 0x07 {
			return i + 1
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
			return i + 2
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == 0x9c {
			return i + size
		}
		i += size
	}
	return len(s)
}

func isUnsafeMetaRune(r rune) bool {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return true
	}
	if r == 0x2028 || r == 0x2029 {
		return true
	}
	if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x200e || r == 0x200f || r == 0x061c {
		return true
	}
	return unicode.IsControl(r)
}
