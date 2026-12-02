// repl_setup.go — REPL 前端装配(#59 拆自 repl.go:783 行逼近 800 红线,
// 按本波 slash.go / rewindCtl 的拆法先拆再继续)。
// 这里集中「终端侧」的装配:screen 单一输出管线、lineSource/cbreak、
// [ui] 配置落地(退出守卫/粘贴折叠/键位行/双 Esc)、通知、改窗、主题自动
// 探测、边框输入框与固定布局;repl() 只消费装好的 frontend。
package main

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/theme"
)

// replFrontend 是装配产物:repl 主循环与后续装配(gate/工具/agent)从这里拿句柄。
type replFrontend struct {
	base     string
	sel      config.Selection
	model    llm.LanguageModel
	agentCfg config.AgentSpec // [agent] 段:构造模型时已用到 api_retries,主循环继续用其余字段
	cur      theme.Theme
	themes   map[string]theme.Theme
	uiCfg    config.UISpec
	scr      *screen
	src      *lineSource
	rs       *replScreen
	bx       *inputBox
	nt       *notifier

	lines    <-chan string
	modeKeys <-chan struct{}
	picks    <-chan string
	sig      chan os.Signal
	resized  <-chan struct{} // SIGWINCH 合流后的重排信号(#35),主循环 select 消费

	// 装配期的收尾动作(close 按 defer 注册的 LIFO 顺序显式还原)。
	cleanups []func()
}

// setupOrCleanup 是「命名返回值 + defer 清理」装配模式的安全壳:body 失败时
// 先对半成品 fe 跑 cleanup,再对外返回 (nil, err)。此前 repl_setup 里写成
// `return nil, err` + `defer fe.close()`:命名返回值被 return nil 抹掉,defer
// 对 nil 调 close() 直接 panic,把真正的配置错误(如非法主题名)吞成 SIGSEGV 栈。
// 调用方拿到 fe==nil 即失败,不会持有已清理的半成品句柄。
func setupOrCleanup[T any](body func() (T, error), cleanup func(T)) (T, error) {
	fe, err := body()
	if err != nil {
		cleanup(fe)
		var zero T
		return zero, err
	}
	return fe, nil
}

// setupReplFrontend 装配前端并启动读循环(go src.run());任何失败都在
// 内部执行已登记的清理(终端状态不留给调用方收拾),成功后清理责任移交
// 调用方的 defer fe.close()。
func setupReplFrontend(themeFlag string) (*replFrontend, error) {
	return setupOrCleanup(func() (*replFrontend, error) { return setupReplFrontendBody(themeFlag) }, func(fe *replFrontend) {
		if fe != nil {
			fe.close()
		}
	})
}

// setupReplFrontendBody 是装配本体:失败路径必须 `return fe, err`(不是 nil),
// 否则外层 cleanup 拿不到 cleanups 还原终端。
func setupReplFrontendBody(themeFlag string) (*replFrontend, error) {
	fe := &replFrontend{}
	config.LoadSecretEnv() // 必须在 Load 之前(secret.env 兜底终端缺的 env)
	fe.base = config.BaseDir()
	sel, err := config.Load()
	if err != nil {
		return fe, fmt.Errorf("provider 配置: %w", err)
	}
	fe.sel = sel
	agentCfg, err := config.LoadAgent() // [agent].api_retries 在构造模型之前就要
	if err != nil {
		return fe, fmt.Errorf("agent 配置: %w", err)
	}
	fe.agentCfg = agentCfg
	history.SetLimits(agentCfg.ToolOutputMaxLines, agentCfg.ToolOutputMaxChars) // 工具输出封顶口
	cur, themes, err := config.LoadTheme(themeFlag)
	ttyDefaultTheme := themeFlag == "" && config.ThemeKey() == "" // 未显式选择:TTY 默认进设计世界
	if err != nil {
		return fe, fmt.Errorf("主题配置: %w", err)
	}
	fe.cur, fe.themes = cur, themes
	SetStatusTheme(cur)
	model, err := llm.NewProvider(sel.Protocol, sel.Model, sel.BaseURL, sel.APIKeyEnv, llm.WithRetries(agentCfg.APIRetries))
	if err != nil {
		return fe, fmt.Errorf("provider 构造: %w", err)
	}
	fe.model = model

	fe.sig = make(chan os.Signal, 1)
	signal.Notify(fe.sig, os.Interrupt)
	// 单一输出管线(#37):整个 TUI 只构造一个 Screen,颜色档位探测一次,
	// 所有写出口(行源/输入框/transcript/状态行/agent/task/spinner)经它。
	fe.scr = newScreen(os.Stdout)
	// 行源(#24):TTY 进 cbreak——Shift+Tab 换档、bracketed paste 多行输入、
	// 自己回显才有这些键;非 TTY(管道/评测/测试)退回逐行 Scanner,
	// 非交互路径零 TTY 假设。退出前必须还原终端:cbreak 不还原,
	// 等于把无回显的终端留给用户 shell。
	fe.src = newLineSource(os.Stdin, fe.scr.writer())
	fe.cleanups = append(fe.cleanups, fe.src.Restore)
	// #56:[keys] 键位配置启动期校验并装进 parser(非法配置点名报错)。
	keyActions, err := loadKeyActions()
	if err != nil {
		return fe, fmt.Errorf("键位配置: %w", err)
	}
	fe.src.parser.SetKeyActions(keyActions)
	fe.scr.proto = fe.src.proto // #36:统一 teardown 关闭 paste/键盘协议
	if fe.src.IsTTY() {
		fe.cleanups = append(fe.cleanups, fe.scr.Teardown) // 正常/Ctrl-C/错误统一收尾(#37);含 resize 后进出 alt
	}
	// SIGWINCH 只在 TTY 注册(#35):非 TTY 连信号都不听,行为零变化。
	// 静默期取 [ui].resize_debounce_ms(0 = 默认 50ms,配置即产品),
	// 所以 [ui] 段在装配期先解一次。
	uiCfg, uierr := config.LoadUI()
	if uierr != nil {
		return fe, fmt.Errorf("ui 配置: %w", uierr)
	}
	fe.uiCfg = uiCfg
	fe.src.SetExitGuard(time.Duration(uiCfg.ExitGuardMs) * time.Millisecond) // #41:两段式 Ctrl-C 窗口
	fe.src.SetPasteFoldMin(uiCfg.PasteFoldMin)                               // #40:粘贴折叠阈值(0 = 关闭)
	fe.src.SetPasteImage(uiCfg.PasteImage)                                   // 图片粘贴档位(off|key|auto)
	fe.src.SetEscEscUndo(uiCfg.EscEscUndo)                                   // #58:双 Esc 撤销开关
	fe.nt = newNotifier(fe.scr.writer(), fe.src.IsTTY())                     // #46
	fe.nt.titleOn, fe.nt.bell = uiCfg.SetTitle, uiCfg.Bell
	setLinkContext(fe.base, fe.src.IsTTY() && uiCfg.Hyperlinks) // #46:OSC 8
	fe.src.notify = fe.nt
	if fe.src.IsTTY() {
		fe.cleanups = append(fe.cleanups, fe.nt.RestoreTitle) // 退出恢复启动标题快照(无快照设空)
	}
	if fe.src.IsTTY() {
		rz := newResizer(time.Duration(uiCfg.ResizeDebounce)*time.Millisecond, syscall.SIGWINCH)
		fe.resized = rz.Events()
		// #65:全屏查看器开着时由查看器自己接改窗通知;它退出后 REPL 靠
		// 「几何是否落后于终端」补做重排(replScreen.resumeViewer)。
		fe.src.rz = rz
		fe.cleanups = append(fe.cleanups, rz.Close)
	}
	// 边框输入框(#31):真终端 + 主题带框才装配;管道/评测/测试路径
	// box 恒为 nil,回显逐字节保持历史行为。
	if ttyDefaultTheme && fe.src.IsTTY() { // TTY 默认主题;管道/评测仍 plain
		want := "spectrum" // #56:探测失败/关闭 → 维持现状
		if uiCfg.ThemeAuto && detectBackgroundLight(fe.src.in, fe.scr.writer(), 150*time.Millisecond) {
			want = "paperwhite" // 亮色终端 → 纸白
		}
		if t, ok := themes[want]; ok {
			fe.cur = t
			SetStatusTheme(t)
		}
	}
	if fe.src.IsTTY() && (statusTheme.InputFrame == "round" || statusTheme.InputFrame == "double") {
		fe.bx = newInputBox(fe.scr.writer(), fe.src.Width)
		fe.bx.vis = fe.src.Height() // 菜单/子框窗口行数预算(#33):全屏给全高
		fe.bx.frame = fe.scr
		fe.bx.SetFiles(scanFileIndex(fe.base, 4000)) // #44A:@ 补全文件索引,启动扫一次
		fe.bx.SetKeyHints(uiCfg.ShowKeyHints)        // #71:输入框底边框键位提示开关
		fe.src.EnableBox(fe.bx)
	}
	// 固定布局装配(#35/#37/#38)收在 replScreen:alt 进出、transcript 视图、
	// 「当前出口」的并发安全快照都在它身上;repl 只在启动/改窗/查看器
	// 返回三个时机调它。start() 推迟到 bannerInfo 就绪后(header 同源)。
	fe.rs = newReplScreen(fe.scr, fe.src)
	fe.rs.bx = fe.bx
	fe.rs.commandTailLines = uiCfg.CommandTailLines
	fe.rs.groupExploration = uiCfg.GroupExploration
	fe.rs.inlineDiffLines = uiCfg.InlineDiffLines // #98:固定布局接收已校验的预览预算。
	statusTTY = fe.src.IsTTY()
	if fe.src.IsTTY() {
		SetStatusOut(fe.scr.writer())
	}
	fe.lines, fe.modeKeys, fe.picks = fe.src.Lines(), fe.src.ModeKeys(), fe.src.Picks()
	go fe.src.run() // 独立 goroutine 读行,主循环才能同时 select 信号
	return fe, nil
}

// close 按注册的 LIFO 顺序执行收尾(与拆分前 defer 语义逐条对应:
// rz.Close → RestoreTitle → Teardown → Restore)。
func (f *replFrontend) close() {
	for i := len(f.cleanups) - 1; i >= 0; i-- {
		f.cleanups[i]()
	}
}
