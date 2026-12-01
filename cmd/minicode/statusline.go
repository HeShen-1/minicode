// REPL 状态行(#24 + 主题系统):回合结束与启动时刷一行底部状态,
//
//	model | profile | 权限档位 | 会话累计 in/out tokens | turn n/N
//
// #83 起渲染本体住在 internal/tui/statusbar(纯函数组件,ADR-0001);本文件是
// 宿主侧的适配器:遗留全局(主题 / TTY / 顶栏去重 / 动效帧)在每次调用时快照成
// statusbar.Config,入口签名不变。状态行的写出、会话展示状态的改写(折算一轮
// 结果、计数归零)与环境段的事实采集留在这里(它们依赖 agent 层与 IO,
// 组件层不得依赖 agent 层)。
//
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
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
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

// statusTheme 是 REPL 当前主题(包级单点:状态行、提示符、横幅、/theme 热切共用)。
// 默认 plain:不设置主题时,一切输出与主题系统引入前一致。
var statusTheme = theme.Plain()

// SetStatusTheme 热切主题(/theme);下一次渲染即生效。
func SetStatusTheme(t theme.Theme) { statusTheme = t }

// foldRun 把一轮结果折进状态行(#25):token 是会话累计(input+output 口径,#4),
// 各轮 RunResult 累加;turn 只保留当前/上一问的 loop 轮次 —— 与回合日志
// 同一个数字、同一语义,状态行里恰好一个 turn 口径。
func foldRun(s *statusbar.State, res agent.RunResult) {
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
func resetSessionCounters(s *statusbar.State) {
	s.TokensIn, s.TokensOut, s.Turn = 0, 0, 0
	s.CtxUsed, s.CacheRead, s.CacheCreation = 0, 0, 0
}

// probeStatusWidth 底栏宽度探测钩子:REPL 接 src.Width(真终端宽);
// 零值(测试/非交互)= 不截断,历史行为逐字节不变。
var probeStatusWidth = func() int { return 0 }

// renderStatusLine 纯渲染:state → 样式化字符串。测试缝,不碰终端。
// 段序与颜色取自 statusTheme;标签/值两级 = 主题的 label/value 色。
func renderStatusLine(s statusbar.State) string {
	return renderStatusLineW(s, 0)
}

// renderStatusLineW 带宽度预算的渲染适配器(w ≤ 0 = 不限宽):把遗留全局快照成
// statusbar.Config 后转给组件(#83)。入口签名不变,既有测试零改动。
func renderStatusLineW(s statusbar.State, w int) string {
	cfg := statusbar.Config{
		Theme:            statusTheme,
		TTY:              statusTTY,
		IdentityInHeader: identityInHeader,
		Tick:             effortTick,
	}
	return statusbar.Render(cfg, s, w)[0] // Render 恒返回 1 行(可为空串)
}

// cardConfig 工具卡的渲染适配器(#88),与 renderStatusLineW 同一做法:每次
// 调用把三个遗留全局(当前主题、OSC 8 链接开关与基路径)快照成 toolcard.Config
// 后交给组件——工具视图与生命周期文件里不再直接读这些全局,plain 判定不动。
func cardConfig() toolcard.Config {
	return toolcard.Config{Theme: statusTheme, Links: hyperlinksOn, LinkBase: linkBase}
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
func printStatus(s statusbar.State) {
	if statusInBox {
		return // 状态行在框下随框刷新;这里不再打印
	}
	fmt.Fprint(statusOut, renderStatusLineW(s, probeStatusWidth())+"\n")
}

// fillHostCwdGit 补齐底栏的环境段(#31):user@host、cwd 短形、git 分支。
// 全部是本地读取,不 exec、不过权限门;拿不到的字段留空(渲染整段隐去)。
func fillHostCwdGit(s *statusbar.State, base string) {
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

// turnLimitNote 撞到 [agent].max_turns 后落在答复下方的一行:收尾轮的总结
// 不等于任务完成,由 harness 如实点名。缺省不限轮,只有显式配置了上限才会出现。
func turnLimitNote(maxTurns int) string {
	return fmt.Sprintf("(已达 %d 轮上限,以上为收尾总结,可继续提问)", maxTurns)
}
