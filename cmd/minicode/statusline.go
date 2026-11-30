// REPL 状态行(#24 + 主题系统):回合结束与启动时刷一行底部状态,
//
//	model | profile | 权限档位 | 会话累计 in/out tokens | turn n/N
//
// 段序、分隔符、两级颜色全部来自当前主题(theme.Theme);plain 主题
// 用 SGR 2 faint 标签 + 256 色 243 值,与主题系统引入前逐字节一致。
// 渲染是纯函数(statusState → string),是测试缝;往终端写只有薄薄一层。
// token 口径只认 input+output(#4):各轮 RunResult 的 TokensIn/TokensOut 会话内累加,
// 其余 usage 字段(缓存类)一律不进数。turn n 是当前/上一问的 loop 轮次 —— 与
// 回合日志同一个数字、同一语义(#25);仅有上限时显示分母。
//
// 打印经 colorprofile.Writer(lipgloss.Writer)自动降级——非 TTY(管道/评测/测试)
// 拿到纯文本,真终端才有颜色。/theme 热切时调 SetStatusTheme 换装。
package main

import (
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
)

// statusTTY 标记状态行是否跑在真终端(#33):档位色只上 TTY,管道逐字节不动。
var statusTTY bool

// statusInBox 框形态主题(#33):状态行钉在输入框下方随框渲染,
// 独立 printStatus 静默(paperwhite 无框与管道路径保持打印)。
var statusInBox bool

// identityInHeader 固定布局顶栏已显示目录/模型(#65):底栏状态行跳过这两段,
// 同一信息在屏幕上一问只出现一次。仅 TTY + alt 置位;line-mode / 非 TTY
// 恒 false,plain 管道/评测字节不变。
var identityInHeader bool

// SetIdentityInHeader 由 replScreen 在几何切换时发布(主 goroutine)。
func SetIdentityInHeader(on bool) { identityInHeader = on }

// effortTick 当前的动效帧号(ticker 递增;渲染层只读)。
var effortTick int

// statusTheme 是 REPL 当前主题(包级单点:状态行、提示词、横幅、/theme 热切共用)。
// 默认 plain:不设置主题时,一切输出与主题系统引入前一致。
var statusTheme = theme.Plain()

// SetStatusTheme 热切主题(/theme);下一次渲染即生效。
func SetStatusTheme(t theme.Theme) { statusTheme = t }

// statusState 是状态行的全部输入(纯数据)。
type statusState struct {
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

// foldRun 把一轮结果折进状态行(#25):token 是会话累计(input+output 口径,#4),
// 各轮 RunResult 累加;turn 只保留当前/上一问的 loop 轮次 —— 与回合日志
// 同一个数字、同一语义,状态行里恰好一个 turn 口径。
func foldRun(s *statusState, res agent.RunResult) {
	s.TokensIn += res.TokensIn
	s.TokensOut += res.TokensOut
	s.Turn = res.Turns
	// ctx 只看最近一次调用的 prompt(#39):三问 10k/15k/20k 显示 20%,不是 45%。
	// 失败/首轮即被打断时没有拿到 usage(全零):沿用上一次的真值——会话上下文
	// 并没有归零,状态行从 62% 跳回 0% 是在撒谎。
	if res.LastUsage.Input > 0 || res.LastUsage.Output > 0 ||
		res.LastUsage.CacheRead > 0 || res.LastUsage.CacheCreation > 0 {
		s.CtxUsed = res.LastUsage.Input
		s.CacheRead = res.LastUsage.CacheRead
		s.CacheCreation = res.LastUsage.CacheCreation
	}
}

// resetSessionCounters /new 的计数归零(#25):token 与 turn 一起回 0,
// 状态行立即体现新会话的起点。
func resetSessionCounters(s *statusState) {
	s.TokensIn, s.TokensOut, s.Turn = 0, 0, 0
	s.CtxUsed, s.CacheRead, s.CacheCreation = 0, 0, 0
}

// probeStatusWidth 底栏宽度探测钩子:REPL 接 src.Width(真终端宽);
// 零值(测试/非交互)= 不截断,历史行为逐字节不变。
var probeStatusWidth = func() int { return 0 }

// renderStatusLine 纯渲染:state → 样式化字符串。测试缝,不碰终端。
// 段序与颜色取自 statusTheme;标签/值两级 = 主题的 label/value 色。
func renderStatusLine(s statusState) string {
	return renderStatusLineW(s, 0)
}

// ctxPercent 是 ctx 条的百分比(#39):只用最近一轮 prompt(CtxUsed)/窗口,
// 夹在 100;窗口未知返回 0(调用方据此走 k 记法,不显示百分比)。
func ctxPercent(s statusState) int {
	if s.CtxWindow <= 0 {
		return 0
	}
	pct := s.CtxUsed * 100 / s.CtxWindow
	if pct > 100 {
		pct = 100
	}
	return pct
}

// ctxBarWidth 矩形进度条的格数(用户 2026-11-23:▰▱ 五格 → 矩形条)。
const ctxBarWidth = 10

// ctxBarColor 进度条分段色:0–40% 绿(ok)/ 41–60% 黄(warn)/ 61–100% 红(err)。
// 主题没配对应色时返回空串(调用方不上色)。
func ctxBarColor(pct int, t theme.Theme) string {
	switch {
	case pct <= 40:
		return t.Colors.Ok
	case pct <= 60:
		return t.Colors.Warn
	default:
		return t.Colors.Err
	}
}

// ctxBars 矩形进度条,与百分比同源:pct 映射到 ctxBarWidth 格,已用格 █、余格 ░。
// 纯文本、不带 SGR——上色由 ctxBarStyled 负责(非 TTY 字节契约不带色)。
func ctxBars(pct int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	fill := (pct*ctxBarWidth + 99) / 100 // 向上取整:1% 起就亮一格,让"刚开始用"可见
	if fill > ctxBarWidth {
		fill = ctxBarWidth
	}
	return strings.Repeat("█", fill) + strings.Repeat("░", ctxBarWidth-fill)
}

// ctxBarStyled 进度条的上色出口:只在 TTY 且主题配了分段色时套 SGR,
// 非 TTY 直接返回纯文本(管道/评测逐字节稳定,AGENTS.md 非交互确定性)。
func ctxBarStyled(pct int) string {
	bar := ctxBars(pct)
	if !statusTTY {
		return bar
	}
	c := ctxBarColor(pct, statusTheme)
	if c == "" {
		return bar
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(c)).Render(bar)
}

// renderStatusLineW 带宽度预算的渲染(w ≤ 0 = 不限宽):
// 超宽时先从右侧整段丢弃(turn/tokens 先牺牲,host/model 保到最后),
// 只剩一段还超宽才硬截断加 …——绝不折行(折行会把底栏撕成两半)。
func renderStatusLineW(s statusState, w int) string {
	t := statusTheme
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
				return dim("ctx ") + val(fmt.Sprintf("%d%% ", pct)) + ctxBarStyled(pct)
			}
			return dim("ctx ") + val(kfmt(s.CtxUsed)) // 窗口未知:最近 prompt 的 k 记法
		case "effort":
			return renderEffortSeg(s.Effort, effortTick) // 彩色+旋转帧(#33)
		case "mode":
			m := string(s.Mode)
			// v2 药丸:非 plain 主题且显式开启时,档位走徽章出口(与 spectrum
			// 的 StatusChips 同款;chipSeg 优先,不会叠两层)。plain 不开,
			// 走原彩色/无色分支,字节不变。
			if statusTTY && t.StatusModePill && m != "default" {
				if c := t.ModeColor(m); c != "" {
					return renderChip(c, m)
				}
			}
			if statusTTY && m != "default" {
				if c := statusTheme.ModeColor(m); c != "" {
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
		if identityInHeader && statusTTY && (name == "cwd" || name == "model") {
			continue
		}
		if r := chipSeg(name, s, seg); r != "" {
			segs = append(segs, r)
		}
	}
	if w <= 0 {
		return label.Render(strings.Join(segs, t.StatusSep))
	}
	for len(segs) > 1 {
		line := label.Render(strings.Join(segs, t.StatusSep))
		if uniseg.StringWidth(ansiStrip(line)) <= w {
			return line
		}
		segs = segs[:len(segs)-1]
	}
	return label.Render(fitHead(strings.Join(segs, t.StatusSep), w))
}

// fitHead 按显示宽从头部保留并加 …(纯文本路径,只在单段仍超宽的退化场景)。
func fitHead(s string, w int) string {
	if w < 1 {
		return ""
	}
	if uniseg.StringWidth(s) <= w {
		return s
	}
	rs := []rune(s)
	acc := 0
	for i, r := range rs {
		rw := uniseg.StringWidth(string(r))
		if acc+rw > w-1 {
			return string(rs[:i]) + "…"
		}
		acc += rw
	}
	return s
}

// fitHeadANSI 按可见宽度截断带 SGR 的行:转义序列原样保留、不占宽度,
// 截断处补 … 并复位样式(否则残色会泄到下一行/滚动区)。
// transcript 的实时更新与回看重画都走这里——旧 fitHead 会把转义字节
// 当可见字符,既提前截断又可能劈开序列。
func fitHeadANSI(s string, w int) string {
	if w < 1 {
		return ""
	}
	if uniseg.StringWidth(ansiStrip(s)) <= w {
		return s
	}
	var b strings.Builder
	acc := 0
	cut := false
	link := "" // 截断点处未闭合的 OSC 8 开链序列(#69:查看器行带链接)
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j < len(s) {
				b.WriteString(s[i : j+1])
				i = j + 1
				continue
			}
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == ']' {
			// OSC(工具行的 OSC 8 链接)整段保留、不占宽度;没有终界就此停笔,不把
			// 半截序列写出去(同 ansiStrip)。#69:查看器行带链接后,截断点落进 OSC
			// 会留下一段未结的 OSC,终端把它后面的整帧都当成 OSC 参数吞掉。
			e := oscEnd(s, i)
			if e < 0 {
				cut = true
				break
			}
			b.WriteString(s[i:e])
			link = osc8Track(link, s[i:e])
			i = e
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := uniseg.StringWidth(string(r))
		if acc+rw > w-1 {
			cut = true
			break
		}
		b.WriteString(s[i : i+size])
		acc += rw
		i += size
	}
	if cut {
		if link != "" {
			b.WriteString("\x1b]8;;\x1b\\") // 截在链接里:先闭链,省略号与其后的帧不再是链接
		}
		b.WriteString("…\x1b[0m")
	}
	return b.String()
}

// statusOut 是状态行的唯一写出口:默认接 lipgloss.Writer(经 colorprofile
// 按终端能力自动降级)。测试缝:REPL 内部状态变化(如 /new 归零,#25)要
// "立即体现",测试据此把它换成一个可观察的 buffer。
var statusOut io.Writer = lipgloss.Writer

// SetStatusOut 把状态行接进 REPL 的单一输出管线(#37);非 TTY 路径不调用,
// 保持 lipgloss.Writer 的历史逐字节口径。
func SetStatusOut(w io.Writer) { statusOut = w }

// printStatus 把状态行写到 statusOut(默认经 lipgloss.Writer 自动按终端能力降级)。
// 宽度探测生效时按终端宽截断,绝不折行。
func printStatus(s statusState) {
	if statusInBox {
		return // 状态行在框下随框刷新;这里不再打印
	}
	fmt.Fprint(statusOut, renderStatusLineW(s, probeStatusWidth())+"\n")
}

// fillHostCwdGit 补齐底栏的环境段(#31):user@host、cwd 短形、git 分支。
// 全部是本地读取,不 exec、不过权限门;拿不到的字段留空(渲染整段隐去)。
func fillHostCwdGit(s *statusState, base string) {
	if u, err := user.Current(); err == nil {
		s.User = u.Username
	}
	if h, err := os.Hostname(); err == nil {
		s.Host = h
	}
	s.Cwd = displayCwd(base)
	s.GitBranch = gitBranch(base)
}

// displayCwd 底栏 cwd 段的显示短形:家目录折成 ~;超长只留 …/尾两段。
func displayCwd(dir string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(dir, home) {
		dir = "~" + strings.TrimPrefix(dir, home)
	}
	if len(dir) > 28 {
		parts := strings.Split(dir, "/")
		if len(parts) > 2 {
			dir = "…/" + strings.Join(parts[len(parts)-2:], "/")
		}
	}
	return dir
}

// gitBranch 读 base 的 git 分支(#31):.git/HEAD 是一次文件读取,不 exec、
// 不过权限门。支持 worktree(.git 是 gitdir 指针文件);detached HEAD 给短
// sha;非 git 目录返回空串(状态行整段隐去)。
func gitBranch(base string) string {
	head, err := readGitHead(base)
	if err != nil || head == "" {
		return ""
	}
	head = strings.TrimSpace(head)
	if ref, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		return ref
	}
	if len(head) > 7 {
		return head[:7]
	}
	return head
}

func readGitHead(base string) (string, error) {
	g := filepath.Join(base, ".git")
	fi, err := os.Stat(g)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		b, err := os.ReadFile(filepath.Join(g, "HEAD"))
		return string(b), err
	}
	// worktree / submodule:.git 是 "gitdir: <path>" 指针文件
	b, err := os.ReadFile(g)
	if err != nil {
		return "", err
	}
	dir, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return "", nil
	}
	h, err := os.ReadFile(filepath.Join(strings.TrimSpace(dir), "HEAD"))
	return string(h), err
}

// renderChip 徽章唯一出口(#77):状态徽章(chipSeg)与档位药丸共用。
// TTY:药丸形态,块内左右各 1 格空白,与文字同段 SGR;主题未设 chip_bg 时加反色
// (块 = 段色、字 = 终端背景)。非 TTY:不加内边距、不加反色,只套 ChipStyle
// (chip_bg 非空才带底色),沿用 ctxBarStyled 的 statusTTY 约定保住管道字节。
func renderChip(fg, text string) string {
	st := theme.ChipStyle(fg, statusTheme.ChipBg)
	if !statusTTY {
		return st.Render(text)
	}
	if statusTheme.ChipBg == "" {
		st = st.Reverse(true)
	}
	return st.Render(" " + text + " ")
}

// chipSeg 光谱徽章(#33):StatusChips 命中的段整段重排为无色文本再上徽章
// 样式;未命中的段走原 seg(plain 契约逐字节不动)。
func chipSeg(name string, s statusState, fallback func(string) string) string {
	fg, ok := statusTheme.StatusChips[name]
	if !ok {
		return fallback(name)
	}
	raw := rawSeg(name, s)
	// #79:档位药丸按档位着色(work=Ok plan=Warn yolo=Err),StatusChips["mode"]
	// 只是未知档位的退路;default 档不画药丸,走原 val(m) 文本分支(与
	// status_mode_pill 的规则一致)。只在 TTY 生效,非 TTY 字节不动。
	if name == "mode" && statusTTY {
		if string(s.Mode) == "default" {
			return fallback(name)
		}
		if c := statusTheme.ModeColor(string(s.Mode)); c != "" {
			fg = c
		}
	}
	if raw == "" {
		return ""
	}
	return renderChip(fg, raw)
}

// rawSeg 徽章段的纯文本(无 SGR;tokens 段在窗口已知时带矩形进度条,不上色)。
func rawSeg(name string, s statusState) string {
	switch name {
	case "host":
		if s.User == "" || s.Host == "" {
			return ""
		}
		return s.User + "@" + s.Host
	case "cwd":
		return s.Cwd
	case "git":
		if s.GitBranch == "" {
			return ""
		}
		return "git " + s.GitBranch
	case "model":
		return s.Model
	case "profile":
		return s.Profile
	case "ctx":
		if s.CtxWindow > 0 {
			pct := ctxPercent(s)
			return fmt.Sprintf("ctx %d%% %s", pct, ctxBars(pct))
		}
		return "ctx " + kfmt(s.CtxUsed)
	case "effort":
		return ansiStrip(renderEffortSeg(s.Effort, effortTick))
	case "mode":
		return string(s.Mode)
	case "tokens":
		base := "in " + strconv.Itoa(s.TokensIn) + " out " + strconv.Itoa(s.TokensOut)
		if s.CtxWindow > 0 {
			pct := ctxPercent(s) // 条与 ctx 段同源,不拿会话累计冒充当前占用
			base += " " + ctxBars(pct) + " " + strconv.Itoa(pct) + "%"
		}
		return base
	default:
		return "turn " + turnValue(s.Turn, s.MaxTurns)
	}
}

func turnValue(turn, max int) string {
	value := strconv.Itoa(turn)
	if max > 0 {
		value += "/" + strconv.Itoa(max)
	}
	return value
}

// turnLimitNote 撞到 [agent].max_turns 后落在答复下方的一行:收尾轮的总结
// 不等于任务完成,由 harness 如实点名。缺省不限轮,只有显式配置了上限才会出现。
func turnLimitNote(maxTurns int) string {
	return fmt.Sprintf("(已达 %d 轮上限,以上为收尾总结,可继续提问)", maxTurns)
}

// kfmt 紧凑计数(#33 状态行六段都要可见):1234 → 1.2k。
func kfmt(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	f := float64(n) / 1000
	if f < 10 {
		return fmt.Sprintf("%.1fk", f)
	}
	return fmt.Sprintf("%dk", int(f))
}
