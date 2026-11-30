// Package statusbar 是 REPL 底栏状态行组件(#82 / #83):纯函数,显式入参,
// 输出行切片,不持状态、不读包级可变全局、不做 IO——组件约定见
// docs/adr/0001-tui-components-are-pure-functions.md。渲染逻辑逐字节搬自
// cmd/minicode/statusline.go;主题、是否 TTY 等环境由调用方在每次调用时
// 快照成 Config 传入(过渡期全局仍住在 cmd/minicode 的适配器里)。
package statusbar

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// State 是状态行的全部输入(纯数据,原 cmd/minicode 的 statusState)。
type State struct {
	Model         string          // provider 选出的模型 id
	Profile       string          // 当前 prompt profile(config)
	Mode          permission.Mode // 当前权限档位(Shift+Tab 热切)
	TokensIn      int             // 会话累计输入 tokens(input 口径,#4)
	TokensOut     int             // 会话累计输出 tokens(output 口径)
	Turn          int             // 当前/上一问的 loop 轮次(与回合日志同口径,#25)
	MaxTurns      int
	CtxWindow     int    // 近似 ctx 窗口 tokens;0=未知,ctx 段退回最近 prompt 的 k 记法(#39)
	CtxUsed       int    // 最近一次模型调用的 prompt tokens(#39):ctx 条的真值,不累积
	CacheRead     int    // 最近一轮缓存命中(展示用,#39)
	CacheCreation int    // 最近一轮缓存写入(展示用,#39)
	Effort        string // 模型思考档位 off|low|medium|high(/effort,#33);空/off 不显示
	User          string // 底栏 host 段的用户名(#31)
	Host          string // 底栏 host 段的主机名(#31)
	Cwd           string // 底栏 cwd 段(显示用短形,#31)
	GitBranch     string // 底栏 git 段;空(非 git 项目)整段隐去(#31)
}

// Config 是状态行的环境输入,调用方每次调用时从宿主快照一份(#82 单次快照:
// 主题只读一次;并发热切的数据竞态原实现本身就是未定义的)。
type Config struct {
	Theme            theme.Theme // 当前主题
	TTY              bool        // 真终端:档位色 / 药丸 / 进度条只在 TTY 上,管道字节不动(#33)
	IdentityInHeader bool        // 固定布局顶栏已显示目录/模型(#65),底栏跳过这两段
	Tick             int         // effort 动效帧号
}

// Render 渲染状态行:恒返回 1 行(可为空串),绝不折行(折行会把底栏撕成两半)。
func Render(cfg Config, s State, w int) []string {
	return []string{render(cfg, s, w)}
}

// render 带宽度预算的渲染(w ≤ 0 = 不限宽):
// 超宽时先从右侧整段丢弃(turn/tokens 先牺牲,host/model 保到最后),
// 只剩一段还超宽才硬截断加 …——绝不折行(折行会把底栏撕成两半)。
func render(cfg Config, s State, w int) string {
	t := cfg.Theme
	label := lipgloss.NewStyle()
	if t.FaintAttr {
		label = label.Faint(true) // plain 兼容:历史行为是 SGR 2 属性而非颜色
	} else if t.StatusLabelColor != "" {
		label = label.Foreground(lipgloss.Color(t.StatusLabelColor))
	}
	var value lipgloss.Style
	if t.StatusValueColor != "" {
		value = lipgloss.NewStyle().Foreground(lipgloss.Color(t.StatusValueColor))
	} else {
		value = lipgloss.NewStyle()
	}
	dim, val := label.Render, value.Render

	seg := func(name string) string {
		switch name {
		case "host":
			if s.User == "" || s.Host == "" {
				return "" // 字段缺失整段隐去,不留悬挂分隔符
			}
			return val(s.User + "@" + s.Host)
		case "cwd":
			if s.Cwd == "" {
				return ""
			}
			return val(s.Cwd)
		case "git":
			if s.GitBranch == "" {
				return ""
			}
			// v2:有字形就用字形替掉 "git " 标签;plain 没字形,原样。
			label := "git "
			if t.StatusGitGlyph != "" {
				label = t.StatusGitGlyph + " "
			}
			return dim(label) + val(s.GitBranch)
		case "model":
			return val(s.Model)
		case "profile":
			return val(s.Profile)
		case "ctx":
			if s.CtxWindow > 0 {
				pct := ctxPercent(s)
				return dim("ctx ") + val(fmt.Sprintf("%d%% ", pct)) + ctxBarStyled(pct, t, cfg.TTY)
			}
			return dim("ctx ") + val(kfmt(s.CtxUsed)) // 窗口未知:最近 prompt 的 k 记法
		case "effort":
			return renderEffortSeg(s.Effort, cfg.Tick) // 彩色+旋转帧(#33)
		case "mode":
			m := string(s.Mode)
			// v2 药丸:非 plain 主题且显式开启时,档位走徽章出口(与 spectrum
			// 的 StatusChips 同款;chipSeg 优先,不会叠两层)。plain 不开,
			// 走原彩色/无色分支,字节不变。
			if cfg.TTY && t.StatusModePill && m != "default" {
				if c := t.ModeColor(m); c != "" {
					return renderChip(t, cfg.TTY, c, m)
				}
			}
			if cfg.TTY && m != "default" {
				if c := t.ModeColor(m); c != "" {
					return lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render(m)
				}
			}
			return val(m)
		case "tokens":
			return dim("in ") + val(strconv.Itoa(s.TokensIn)) + dim(" out ") + val(strconv.Itoa(s.TokensOut))
		default: // turn
			if s.MaxTurns <= 0 {
				return dim("turn ") + val(strconv.Itoa(s.Turn))
			}
			return dim("turn ") + val(strconv.Itoa(s.Turn)) + dim("/") + val(strconv.Itoa(s.MaxTurns))
		}
	}
	segs := make([]string, 0, len(t.StatusSegments))
	for _, name := range t.StatusSegments {
		// #65:顶栏已经给出同一个目录与模型,底栏不再重复;只在 TTY alt 生效,
		// 非交互路径的段序与字节完全不动。
		if cfg.IdentityInHeader && cfg.TTY && (name == "cwd" || name == "model") {
			continue
		}
		if r := chipSeg(t, cfg.TTY, cfg.Tick, name, s, seg); r != "" {
			segs = append(segs, r)
		}
	}
	if w <= 0 {
		return label.Render(strings.Join(segs, t.StatusSep))
	}
	for len(segs) > 1 {
		line := label.Render(strings.Join(segs, t.StatusSep))
		if uniseg.StringWidth(tui.Strip(line)) <= w {
			return line
		}
		segs = segs[:len(segs)-1]
	}
	return label.Render(tui.FitHead(strings.Join(segs, t.StatusSep), w))
}
