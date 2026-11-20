// repl.go — REPL 会话主循环(#25 起,持续演进)。
// 从 main.go 拆出:main.go 留 CLI 装配与纯辅助函数,这里只放 repl 会话本体
// (AGENTS 模块规模:超过 800 行的文件不加新功能,先拆再继续)。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/mdrender"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/task"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/todos"
	"github.com/HeShen-1/minicode/internal/tools"
)

// repl 与 eval 走同一条配置路径:LoadSecretEnv(兜底 env)→ config.Load(选 provider)
// → llm.NewProvider(protocol 决定适配器)。密钥只在环境变量里,不落盘。
// 主题(themeFlag --theme > toml > plain)在 provider 之后装载:主题错误
// 与配置错误同待遇——启动即报错点名,绝不静默回落。
func repl(mode permission.Mode, resumeID, themeFlag string) error {
	config.LoadSecretEnv() // 必须在 Load 之前(secret.env 兜底终端缺的 env)
	base := config.BaseDir()
	sel, err := config.Load()
	if err != nil {
		return fmt.Errorf("provider 配置: %w", err)
	}
	cur, themes, err := config.LoadTheme(themeFlag)
	ttyDefaultTheme := themeFlag == "" && config.ThemeKey() == "" // 未显式选择:TTY 默认进设计世界
	if err != nil {
		return fmt.Errorf("主题配置: %w", err)
	}
	SetStatusTheme(cur)
	model, err := llm.NewProvider(sel.Protocol, sel.Model, sel.BaseURL, sel.APIKeyEnv)
	if err != nil {
		return fmt.Errorf("provider 构造: %w", err)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	// 单一输出管线(#37):整个 TUI 只构造一个 Screen,颜色档位探测一次,
	// 所有写出口(行源/输入框/transcript/状态行/agent/task/spinner)经它。
	scr := newScreen(os.Stdout)
	// 行源(#24):TTY 进 cbreak——Shift+Tab 换档、bracketed paste 多行输入、
	// 自己回显才有这些键;非 TTY(管道/评测/测试)退回逐行 Scanner,
	// 非交互路径零 TTY 假设。退出前必须还原终端:cbreak 不还原,
	// 等于把无回显的终端留给用户 shell。
	src := newLineSource(os.Stdin, scr.writer())
	defer src.Restore()
	// #56:[keys] 键位配置启动期校验并装进 parser(非法配置点名报错)。
	keyActions, err := loadKeyActions()
	if err != nil {
		return fmt.Errorf("键位配置: %w", err)
	}
	src.parser.SetKeyActions(keyActions)
	scr.proto = src.proto // #36:统一 teardown 关闭 paste/键盘协议
	if src.IsTTY() {
		defer scr.Teardown() // 正常/Ctrl-C/错误统一收尾(#37);含 resize 后进出 alt
	}
	// SIGWINCH 只在 TTY 注册(#35):非 TTY 连信号都不听,行为零变化。
	// 静默期取 [ui].resize_debounce_ms(0 = 默认 50ms,配置即产品),
	// 所以 [ui] 段在装配期先解一次。
	uiCfg, uierr := config.LoadUI()
	if uierr != nil {
		return fmt.Errorf("ui 配置: %w", uierr)
	}
	src.SetExitGuard(time.Duration(uiCfg.ExitGuardMs) * time.Millisecond) // #41:两段式 Ctrl-C 窗口
	src.SetPasteFoldMin(uiCfg.PasteFoldMin)                               // #40:粘贴折叠阈值(0 = 关闭)
	keyHintsEnabled = uiCfg.ShowKeyHints                                  // #42:框底键位行开关
	src.SetEscEscUndo(uiCfg.EscEscUndo)                                    // #58:双 Esc 撤销开关
	nt := newNotifier(scr.writer(), src.IsTTY())                          // #46
	nt.titleOn, nt.bell = uiCfg.SetTitle, uiCfg.Bell
	setLinkContext(base, src.IsTTY() && uiCfg.Hyperlinks) // #46:OSC 8
	src.notify = nt
	if src.IsTTY() {
		defer nt.RestoreTitle() // 退出恢复启动标题快照(无快照设空)
	}
	var rz *resizer
	var resized <-chan struct{}
	if src.IsTTY() {
		rz = newResizer(time.Duration(uiCfg.ResizeDebounce)*time.Millisecond, syscall.SIGWINCH)
		resized = rz.Events()
		defer rz.Close()
	}
	// 边框输入框(#31):真终端 + 主题带框才装配;管道/评测/测试路径
	// box 恒为 nil,回显逐字节保持历史行为。
	if ttyDefaultTheme && src.IsTTY() { // TTY 默认主题;管道/评测仍 plain
		want := "spectrum" // #56:探测失败/关闭 → 维持现状
		if uiCfg.ThemeAuto && detectBackgroundLight(src.in, scr.writer(), 150*time.Millisecond) {
			want = "paperwhite" // 亮色终端 → 纸白
		}
		if t, ok := themes[want]; ok {
			cur = t
			SetStatusTheme(t)
		}
	}
	var bx *inputBox
	if src.IsTTY() && (statusTheme.InputFrame == "round" || statusTheme.InputFrame == "double") {
		bx = newInputBox(scr.writer(), src.Width)
		bx.vis = src.Height() // 菜单/子框窗口行数预算(#33):全屏给全高
		bx.frame = scr
		bx.SetFiles(scanFileIndex(base, 4000)) // #44A:@ 补全文件索引,启动扫一次
		src.EnableBox(bx)
	}
	// 固定布局装配(#35/#37/#38)收在 replScreen:alt 进出、transcript 视图、
	// 「当前出口」的并发安全快照都在它身上;main.go 只在启动/改窗/查看器
	// 返回三个时机调它。start() 推迟到 bannerInfo 就绪后(header 同源)。
	rs := newReplScreen(scr, src)
	rs.bx = bx
	statusTTY = src.IsTTY()
	if src.IsTTY() {
		SetStatusOut(scr.writer())
	}
	lines, modeKeys := src.Lines(), src.ModeKeys()
	picks := src.Picks()
	go src.run() // 独立 goroutine 读行,主循环才能同时 select 信号

	// 权限门(#17):档位来自 --mode,规则来自 [permissions] 配置段,
	// 问询端读同一 stdin(REPL 与工具共享行源);命令 always-allow
	// 永久写项目配置,文件批准仅本会话。EOF = 拒绝,fail-safe。
	rules, err := config.LoadPermissions()
	if err != nil {
		return fmt.Errorf("permissions 配置: %w", err)
	}
	ask := func(req permission.Request, reason string) (bool, bool) {
		// TTY:模态/文本三段式由行源接管,按键不进编辑缓冲;非 TTY
		// (管道/评测)仍从行通道读,EOF = 拒绝,fail-safe。
		if src.IsTTY() {
			return src.AskPermission(req, reason)
		}
		l, ok := <-lines
		if !ok {
			return false, false
		}
		switch strings.ToLower(strings.TrimSpace(l)) {
		case "y":
			return true, false // 一次
		case "a":
			return true, true // 总是:命令规则永久落项目配置,文件批准仅本会话
		default:
			return false, false
		}
	}
	gate := permission.NewGate(mode, rules, ask, config.AppendAllowCommands)
	// read-before-edit 登记簿(#20):活会话由 read_file 喂,resume 时从
	// 事件流继承(feedReads);edit_file 动手前查同一本簿。
	reads := tools.NewReadTracker()
	todoStore := todos.NewStore() // #47:todo 真值(工具写入 → 事件流 + 常驻面板)

	// #48:命令 runner 要在工具装配前建好——它持超时、后台任务表与流式回调。
	// toolView/chrome 也提前到此处:newCommandHooks 必须在 toolset 之前绑到它,
	// 否则 Started 回调拿不到刚落下的运行行。
	toolView := newToolView(nil, src.Width, base)
	toolView.SetTaskProgress(uiCfg.TaskProgress) // #49:[ui].task_progress
	chrome := &replChrome{w: dynamicWriter{get: rs.out}, tool: toolView}
	flow := &turnFlow{}
	chrome.flow = flow
	rs.tool = toolView
	src.SetToolToggle(toolView.Toggle)
	// #50:权限模态看全文。write/edit 现在把变更前后原文放进 Request,
	// 这里开真正的全屏查看器(行号可靠、z 展开可用);拿不到原文的
	// 生产方(只有折叠文本)退回文本模式。
	src.diffViewer = func(req permission.Request) {
		if req.OldText != "" || req.NewText != "" {
			runDiffViewer(scr, src, req.OldText, req.NewText, req.AbsPath) // #56:按扩展名着色
			return
		}
		runDiffViewerText(scr, src, req.Diff)
	}
	if bx != nil {
		bx.SetPickerPreview(sessionPickerPreview) // #52:/resume 选中项 3 行预览
	}
	src.pickerType = func(text string) { // #52:子框内打字即时过滤(只针对 /resume)
		if bx == nil || bx.PickerPrefix() != "/resume " {
			return
		}
		resumeFilter += text
		bx.OpenPicker(sessionPickerRows(), sessionPickerIDs(), "/resume ")
	}
	agentCfg, err := config.LoadAgent()
	if err != nil {
		return fmt.Errorf("agent 配置: %w", err)
	}
	cmdHooks := newCommandHooks(toolView, nt)
	cmdRunner := tools.NewCommandRunner(
		tools.WithCommandTimeout(time.Duration(agentCfg.CommandTimeoutMS)*time.Millisecond),
		tools.WithCommandHooks(cmdHooks),
		tools.WithInteractiveExtra(agentCfg.InteractiveExtra), // 评审 #17:交互黑名单配置口
	)
	// toolset 工厂(#22):主 registry 与 task 子代理共用同一工厂——工具进工厂,
	// 主会话与子代理两端同享(子代理侧 task 已剔除,禁止嵌套 spawn)。
	toolset := func(gate *permission.Gate) []tools.Tool {
		return toolsetList(base, gate, reads, cmdRunner)
	}
	// 会话事件流(#16):首问落盘,一会话一 JSONL,append-only。
	// 每个事件都 fsync,进程崩溃不丢已写入历史;落盘失败只停用记录,不影响会话。
	// 提前建 recorder:task 子代理的血缘(parent_session_id)取自父会话文件。
	rec := sessions.New(sessions.Dir())
	defer rec.Close()
	// #47:todo 全量替换 → 事件流落盘 + 常驻面板原地重画(不刷 transcript)。
	todoStore.OnChange(func(items []todos.Item) {
		rec.Todo(items)
		if rs.inAlt() {
			rs.drawHeader()
		}
	})
	// 权限审计(#28):主门的判定终局落进会话事件流——auto 档的弹窗频率、
	// 拒绝原因分布、批准了什么,观测数据喂后续决策。载荷映射显式:会话
	// 格式归 sessions 所有;审计是旁路,rec 未开会话时落点自动 no-op。
	gate.SetAudit(func(a permission.PermissionAudit) {
		rec.PermissionDecision(sessions.PermissionDecision{
			Tool:     a.Tool,
			Action:   string(a.Action),
			Mode:     string(a.Mode),
			Decision: string(a.Decision),
			Asked:    a.Asked,
			Answer:   a.Answer,
			Reason:   a.Reason,
			Detail:   a.Detail,
		})
	})
	var agRef *agent.Agent     // Deps 懒取当前主模型(#33 评审 #2):ag 构造后回填
	modelPtrMeta := &sel.Model // 主模型名懒取;setModel 与 task 同源
	parentTools := toolset(gate)
	if agentCfg.TodoTool { // #47:todo 工具可关;子代理走 toolset 工厂,不含 todo
		parentTools = append(parentTools, tools.NewTodo(todoStore))
	}
	parentTools = append(parentTools, task.NewTool(task.Deps{
		Base:             base,
		Mode:             mode,
		Rules:            rules,
		Ask:              ask,
		Persist:          config.AppendAllowCommands,
		Toolset:          toolset,
		MainModelGet:     func() llm.LanguageModel { return agRef.Model }, // /model 热切跟随(评审 #2)
		MainModelNameGet: func() string { return *modelPtrMeta },
		SessionsRoot:     sessions.Dir(),
		ParentID:         func() string { return task.SessionID(rec.Path()) },
		Out:              dynamicWriter{get: rs.out},           // #38:子代理进度行落 transcript 块,不旁路 stdout
		Progress:         newTaskProgressBridge(toolView, rec), // #49:嵌套进度块 + 主会话节流事件
	}))
	// #57:MCP server(无配置零开销):启动时发现工具清单注入 prompt,
	// 发现完即停进程;首次调用才真正 spawn(惰性)。
	mcpCfg, err := config.LoadMCP()
	if err != nil {
		return fmt.Errorf("mcp 配置: %w", err)
	}
	mcpMgr := mcp.NewManager(mcpCfg)
	mcpMgr.Discover()
	parentTools = append(parentTools, mcpMgr.ToolDefs(gate)...)
	reg := tools.NewRegistry(parentTools...)
	meta := sessions.CollectMeta()
	metaPtr := &meta       // /model 热切同步已开会话元信息(#33 评审 #3)
	meta.Model = sel.Model // #15 之后实际用的模型来自 provider 配置,元信息必须同源
	// 进度行统一经 Screen(#37);固定布局下经 transcript 记账(动态出口,
	// 改窗后自然跟随,#38)。replChrome.w 持动态 writer:不再被 resize 原地改。
	// 实时工具行与命令 runner 已在 toolset 装配前建好(见上)。
	ag := &agent.Agent{
		Model:  model,
		System: config.SystemPromptFor(config.Profile(), mode),
		Tools:  reg,
		Out:    dynamicWriter{get: rs.out}, // 状态/中断文案进 transcript 块(#38),不直写 stdout
		Events: rec,                        // agent loop 的 turn/message 事件走同一记录器
		Opts:   config.GenerateOpts(),      // #18 + #33:[effort] 键/env 兜底;nil = thinking 关
		Chrome: chrome,                     // 进度行按主题着色(热切即时生效)
	}
	agRef = ag // task 子代理懒取当前主模型(#33 评审 #2)
	// 启动横幅 = 主题的第一屏(plain 的 "line" 形态:管道与历史 printf 逐字节
	// 一致,真终端换成吉祥物形态 #31;其余主题 quiet/boot/wordmark)。
	// TTY 横幅用短形目录防整行折行(2026-11-18 实机截图:满路径把第三行顶爆)。
	// 输出经单一 Screen 管线(#37):非 TTY 由 colorprofile 剥色。
	bannerInfo := theme.BannerInfo{
		Version:  config.Version,
		Provider: sel.Name,
		Model:    sel.Model,
		Profile:  config.Profile(),
		Mode:     string(gate.Mode()),
		Dir:      base,
		DirShort: displayCwd(base),
		IsTTY:    src.IsTTY(),
		Clock:    time.Now().Format("15:04:05"),
	}
	// 固定布局此刻装配(#35):header 文本与横幅同源(模型热切后 drawHeader
	// 闭包读 bannerInfo,不再各记一份)。line-mode 也建 transcript——矮屏期间
	// 的输出同样记块,窗口长高后 repaint 完整重放,不丢字(#35)。
	rs.header = func() string {
		base := altLayout{}.headerText(bannerInfo.Model, bannerInfo.DirShort)
		if panel := todoPanel(todoStore); panel != "" {
			return base + "   " + panel // #47:常驻面板挂在 header 行,原地重画不刷屏
		}
		return base
	}
	nt.SetTitle(bannerInfo.Model, bannerInfo.DirShort) // #46:启动设标题
	rs.start()
	if rs.trans != nil {
		rs.trans.writeLines(statusTheme.BannerLines(bannerInfo))
	} else {
		statusTheme.WriteBanner(scr.writer(), bannerInfo)
	}
	// 状态行(#24):启动即刷一行;此前提后刷时机不变;回合结束与 Shift+Tab
	// 换档时各刷一次;/new 立即刷归零行(#25)。宽度探测接终端:底栏超宽
	// 从右整段丢弃,绝不折行(折行会撕碎单行底栏的形态)。
	probeStatusWidth = src.Width
	status := statusState{
		Model:    sel.Model,
		Profile:  config.Profile(),
		Mode:     gate.Mode(),
		MaxTurns: config.MaxTurns,
	}
	fillHostCwdGit(&status, base) // 底栏环境段(#31):user@host / cwd / git 分支
	if bx != nil {                // 状态行钉在框下随框渲染(#33 反馈)
		statusInBox = true // 框形态:独立 printStatus 静默
	}
	refreshBoxStatus := func() { // 主 goroutine 快照状态行;读 goroutine 只读字符串(防数据竞争)
		if bx != nil {
			w := probeStatusWidth() - 1 // 与框同款 w-1 余量(评审:全宽会触发 pending-wrap 漂移)
			if w < 40 {
				w = 40
			}
			bx.SetStatusText(renderStatusLineW(status, w))
			bx.SetStatusSnapshot(status, w) // effort 动效 ticker 换帧复算用(#33)
		}
	}
	// 上下文窗口 = 显式配置优先,否则取模型支持的最大值(GLM = 1M)。
	// 与 effort 无关:选思考程度既不改生成上限也不改上下文窗口。
	// (uiCfg 在装配期已解出,这里只取值。)
	ctxConfigured := uiCfg.ContextWindow
	status.CtxWindow = contextWindowFor(status.Model, ctxConfigured)
	effortLvl, err := config.LoadEffort()
	if err != nil {
		return fmt.Errorf("effort 配置: %w", err)
	}
	status.Effort = effortLvl
	effortPtr := &effortLvl
	refreshBoxStatus() // 首帧快照(effort 已装载;CtxWindow 亦已定)
	printStatus(status)
	// #47:plan 档 todo 审批钩子。prePlanMode 记住进 plan 前的档位,批准即切回。
	prePlanMode := mode
	ag.PlanHook = &replPlanHook{
		gate: gate, rec: rec, src: src, scr: scr,
		prevMode: func() permission.Mode { return prePlanMode },
		onApprove: func(m permission.Mode) {
			gate.SetMode(m)
			status.Mode = m
			mode = m
			ag.System = config.SystemPromptFor(config.Profile(), m)
			refreshBoxStatus()
		},
	}
	// effort 动效(#33):思考开启时底栏 effort 段旋转帧(400ms/帧);
	// 框不在场 Redraw 自行 no-op;repl 退出即停。
	stopTick := make(chan struct{})
	if bx != nil {
		go func() {
			tk := time.NewTicker(400 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-stopTick:
					return
				case <-tk.C:
					if (effortPtr == nil || *effortPtr == "" || *effortPtr == "off") && !bx.GaugeActive() {
						continue // effort 关且数轴没开:不动
					}
					effortTick++
					snap, w := bx.StatusSnapshot()
					if w > 0 {
						bx.SetStatusText(renderStatusLineW(snap, w))
						src.ReDrawCurrent()
					}
				}
			}
		}()
		defer close(stopTick)
	}
	messages := []llm.Message{}                   // 跨轮历史:模型唯一的记忆
	shell := shellState{enabled: uiCfg.BangShell} // #44B
	quit := false
	if resumeID != "" {
		// --resume(#19):只重建对话,不重跑工具副作用(与 /resume 同一条语义)。
		if err := resumeInto(scr.writer(), &messages, reads, base, resumeID); err != nil {
			return err
		}
		// #47:resume 重放恢复 todo 面板状态(静默 Load,不重写事件流)。
		if path, err := sessions.ResolvePath(sessions.Dir(), base, resumeID); err == nil {
			// #53 A:续写原会话文件——新事件追加进去,真相不分裂成两个 JSONL。
			if err := rec.Adopt(path); err != nil {
				fmt.Fprintf(scr.writer(), "警告: 接管会话文件失败(%v),新对话将另开新文件\n", err)
			}
			if f, err := os.Open(path); err == nil {
				if items, e := sessions.TodoState(f); e == nil {
					todoStore.Load(items)
					if rs.inAlt() {
						rs.drawHeader()
					}
				}
				f.Close()
			}
		}
	}

	curSel := sel // 当前 selection:裸 id 回退落这里,不落启动值(评审 #1)
	// 内置斜杠命令(#25):指针直通 repl 的活局部量,/new 在提问入口就地复位。
	cmdOut := io.Writer(scr.writer()) // 斜杠命令输出并入单一管线(#37)
	slash := &slashState{
		messages:  &messages,
		rec:       rec,
		meta:      &meta,
		model:     sel.Model,
		modelMeta: modelPtrMeta,
		status:    &status,
		themes:    themes,
		base:      base,
		reads:     reads,
		quit:      &quit,
		out:       cmdOut, // 输出后下一次框落位随文流(#33)
		box:       bx,
		refresh:   refreshBoxStatus,
		setEffort: func(level string) { // /effort 热切(#33):agent opts 即时生效
			*effortPtr = level
			ag.Opts = config.EffortOptsFor(level)
			status.Effort = level
			refreshBoxStatus()
		},
		setModel: func(target string) { // /model 热切(#33):provider 名或裸 id
			// 先按名字匹配 provider(评审:此前把 LoadProvider 的一切错误
			// 都当"裸 id"回退到启动 provider,热切后会静默打错后端)
			isProvider := false
			for _, pe := range config.ListProviders() {
				if pe.Name == target {
					isProvider = true
					break
				}
			}
			if isProvider {
				if p, err := config.LoadProvider(target); err == nil {
					curSel = p
				} else {
					fmt.Fprintf(cmdOut, "provider %s 配置错误: %v\n", target, err)
					return
				}
			} else {
				// 裸模型 id:落在「当前」selection 上,不是启动值(评审 #1)
				cs := curSel
				cs.Model = target
				curSel = cs
			}
			nm, err := llm.NewProvider(curSel.Protocol, curSel.Model, curSel.BaseURL, curSel.APIKeyEnv)
			if err != nil {
				fmt.Fprintf(cmdOut, "模型切换失败: %v\n", err)
				return
			}
			ag.Model = nm
			status.Model = curSel.Model
			status.CtxWindow = contextWindowFor(status.Model, ctxConfigured) // 上下文随模型走,与 effort 无关
			*modelPtrMeta = curSel.Model
			metaPtr.Model = curSel.Model    // 已开/将开会话的 meta 同步(评审 #3)
			bannerInfo.Model = curSel.Model // 横幅/状态页同源(评审 minor)
			bannerInfo.Provider = curSel.Name
			fmt.Fprintf(cmdOut, "模型已切换: %s(provider=%s)\n", curSel.Model, curSel.Name)
			nt.SetTitle(curSel.Model, displayCwd(base)) // #46:热切刷新标题
			refreshBoxStatus()
		},
		listModels: func() ([]string, error) { // /model 无参候选(#33 反馈轮 11)
			return llm.FetchModelIDs(curSel.Protocol, curSel.BaseURL, curSel.APIKeyEnv)
		},
		doCompact: func() { // /compact(#33):模型摘要替换旧历史
			history.CompactNow(context.Background(), ag.Model, &messages, cmdOut, rec)
		},
		effort:     &status.Effort,
		src:        src,
		scr:        scr,
		layout:     rs, // 查看器返回后重画 REPL(#37:viewer 进出与 REPL 同一出口)
		info:       &bannerInfo,
		statusSt:   &status,
		banner:     func() { rs.reprintTheme(bannerInfo) },
		clearQueue: func() { src.ClearQueue() },                                   // #44C
		setTitle:   func() { nt.SetTitle(bannerInfo.Model, bannerInfo.DirShort) }, // #46
		tasks:      cmdRunner.Background(),                                        // #48
		mcp:        mcpMgr, // #57
	}

	// #55:项目命令启动期先校验一次(非法配置点名报错,绝不静默);之后每问 lazy 重读。
	if err := reloadCustomCommands(base); err != nil {
		return fmt.Errorf("自定义命令配置: %w", err)
	}
	customCmdWarned := false

	// #51:undo/redo 栈(栈深 10)+ 恢复动作。undo 不碰文件系统、不收回权限授权。
	undoStack, redoStack := rewindStack{}, rewindStack{}
	checkpoint := func() {
		rec.Checkpoint(len(messages), status.Turn, status.TokensIn, status.TokensOut,
			status.CacheRead, status.CacheCreation)
	}
	doUndo := func() string {
		snap, ok := undoStack.pop()
		if !ok {
			return ""
		}
		redoStack.push(snapshotRewind(messages, reads, status))
		restoreRewind(&messages, reads, &status, snap)
		// #53 B:undo/redo 落 restore 事件(恢复态整段直存),不再用条数检查点——
		// compact 会 splice 改写历史,条数跨压缩必错位;直存让 --resume 重放
		// 与内存态逐消息相等。
		rec.Restore(messages, status.Turn, status.TokensIn, status.TokensOut,
			status.CacheRead, status.CacheCreation)
		refreshBoxStatus()
		return fmt.Sprintf("已撤销最近一问,历史回到 %d 条消息(turn %d)。文件系统改动不回滚,请配合 git 检查点;会话内 always-allow 授权保留。",
			len(messages), status.Turn)
	}
	doRedo := func() string {
		snap, ok := redoStack.pop()
		if !ok {
			return ""
		}
		undoStack.push(snapshotRewind(messages, reads, status))
		restoreRewind(&messages, reads, &status, snap)
		rec.Restore(messages, status.Turn, status.TokensIn, status.TokensOut, // #53 B:同 undo
			status.CacheRead, status.CacheCreation)
		refreshBoxStatus()
		return fmt.Sprintf("已重做一问,历史恢复到 %d 条消息(turn %d)。", len(messages), status.Turn)
	}
	slash.undo, slash.redo = doUndo, doRedo
	// #54:/init 扫描项目生成 AGENTS.md 模板(一次模型调用,不污染会话事件流)。
	// 取 ag.Model 而非启动 model:/model 热切后 /init 跟随当前后端。
	slash.doInit = func() string { return runInit(ag.Model, base) }
	// #52:续最近会话 / 分叉当前历史。
	slash.doContinue = func() string {
		id := sessions.Latest(sessions.Dir(), base)
		if id == "" {
			return "没有可续的会话。"
		}
		if err := resumeInto(scr.writer(), &messages, reads, base, id); err != nil {
			return "续聊失败: " + err.Error()
		}
		undoStack, redoStack = rewindStack{}, rewindStack{}
		if path, e := sessions.ResolvePath(sessions.Dir(), base, id); e == nil {
			// #53 A:续写原会话文件(与 --resume 同一语义);失败降级新文件并点名。
			if e := rec.Adopt(path); e != nil {
				return "已重建历史,但接管会话文件失败(将另开新文件): " + e.Error()
			}
			if f, e := os.Open(path); e == nil {
				if items, e := sessions.TodoState(f); e == nil {
					todoStore.Load(items)
				}
				f.Close()
			}
		}
		return fmt.Sprintf("已续最近会话 %s(重建 %d 条历史,续写同一文件)。", id, len(messages))
	}
	slash.doFork = func() string {
		id, err := rec.Fork()
		if err != nil {
			return "分叉失败: " + err.Error()
		}
		return fmt.Sprintf("已分叉为新会话 %s(完整复制事件流,原会话不变);用 minicode --resume %s 继续。", id, id)
	}

	// #48:退出前若有活后台任务,确认杀掉还是孤儿化。所有退出出口统一走这里。
	exitWithTasks := func() {
		tasks := cmdRunner.Background()
		if tasks.Live() == 0 {
			return
		}
		if confirmExitTasks(scr, src, tasks) {
			tasks.KillAll()
			fmt.Fprintln(scr.writer(), "已杀掉全部后台任务。")
		} else {
			for _, t := range tasks.LiveTasks() {
				fmt.Fprintf(scr.writer(), "后台任务 #%d (pid %d) 已孤儿化,进程继续运行。\n", t.ID, t.PID)
			}
		}
	}

	pending := ""
	for {
		var line string
		if pending != "" { // #44C:回合结束自动取队头作为下一问,跳过等输入
			line, pending = pending, ""
		} else {
			// 回到等输入态只从这一个出口重绘(Review #12/#13)。框形态(#31)
			// 走 DrawPromptBox(自带主题快照与光标控制,写经单一 Screen,#37);
			// 行形态的主题化提示词也经 Screen:非 TTY 剥色,
			// plain 本就无色、逐字节不变。
			if src.UseBox() {
				// Fresh placement \n handled inside DrawPrompt (only when box not on screen):
				// 新落位的换行收进 DrawPrompt(仅框不在屏时);shift+tab 回环是纯重画,
				// 在这里补换行会每按一次把整框下推一行、顶边框叠一层(实机截图 9)
				src.DrawPromptBox()
			} else {
				fmt.Fprint(scr.writer(), replPrompt(src))
			}
			select {
			case l, ok := <-lines:
				if !ok {
					fmt.Fprintln(scr.writer(), "\n"+statusTheme.RenderExit())
					exitWithTasks()
					return nil
				}
				line = l
			case <-modeKeys: // Shift+Tab(#24):default → work → plan → yolo 循环,即时生效
				next := permission.NextMode(gate.Mode())
				if next == permission.ModePlan { // #47:记住进 plan 前的档位,审批通过后切回
					prePlanMode = gate.Mode()
				}
				status.Mode = next
				gate.SetMode(status.Mode)
				refreshBoxStatus()
				continue
			case cmd := <-picks: // 子框选中(#33 /resume、/theme):取到的已是完整命令
				if cmd != "" {
					runSlash(cmd, slash)
					if quit {
						exitWithTasks()
						return nil
					}
				}
				continue
			case <-sig:
				src.ClearBox() // 等待输入时 Ctrl-C:框退场不留残影
				fmt.Fprintln(scr.writer(), "\n(已中断退出)")
				exitWithTasks()
				return nil
			case <-resized: // 改窗:重算几何/滚动区/折行/输入框(#35)
				rs.resize()
				continue
			case <-src.Exits(): // #41:两段式 Ctrl-C 二次确认;统一收尾走 defer scr.Teardown
				src.ClearBox()
				fmt.Fprintln(scr.writer(), "\n(已退出)")
				exitWithTasks()
				return nil
			case <-src.Redraws(): // #41:Ctrl-L 整屏重画(不丢历史/草稿/回看位置)
				rs.redraw()
				continue
			case <-src.Helps(): // #42:? 快捷键面板(overlay,复用查看器机制)
				runKeyPanel(scr, src)
				rs.resumeViewer()
				continue
			case <-src.Undos(): // #58:空闲空缓冲双 Esc = /undo(提示与 /undo 同款)
				runSlash("/undo", slash)
				continue
			case <-src.Viewers(): // #43:空闲 Ctrl-O 全场 transcript 查看器
				if rs.inAlt() {
					runTranscriptViewer(scr, src, rs.trans, rs.tool)
					rs.resumeViewer()
				}
				continue
			case <-src.Scrollbacks(): // #43:[ 之后会话转 line-mode
				rs.leaveAlt()
				continue
			case <-src.Editors(): // #45:Ctrl-G 外部编辑器改写缓冲
				src.ClearBox() // 让编辑器独占终端
				src.SuspendReader()
				// 协议让位(评审修复):编辑器退出时会自发关 bracketed paste,
				// 而 proto.on 仍真——不重新 Enable,多行粘贴从此逐行提交。
				src.proto.Disable()
				if text, ok := openInputEditor(src.Current(), scr.writer()); ok {
					src.SetBufferText(text) // 整块替换,记为一步撤销
				}
				src.proto.Enable()
				src.ResumeReader()
				continue // 回到循环顶重画框
			case <-src.Todos(): // #47:Ctrl-T 全屏 todo 面板
				runViewer(scr, src, []viewTab{{Name: "todo", Lines: todoPanelLines(todoStore)}}, 0)
				rs.resumeViewer()
				continue
			}
		}
		// #55:每问读取前 lazy 重读 .minicode/commands/(增删下一问生效)。
		// 运行期校验失败只提示一次并保留上一版好表,不打断会话。
		if err := reloadCustomCommands(base); err != nil {
			if !customCmdWarned {
				fmt.Fprintf(scr.writer(), "自定义命令加载失败(保留上一版):%v\n", err)
				customCmdWarned = true
			}
		} else {
			customCmdWarned = false
		}
		q := strings.TrimSpace(line)
		if q == "" {
			continue
		}
		if q == "exit" || q == "quit" {
			exitWithTasks()
			return nil
		}
		if strings.HasPrefix(q, "/") { // 斜杠一律本地消化,绝不直接发给模型
			runSlash(q, slash)
			if quit {
				exitWithTasks()
				return nil
			}
			if slash.pendingPrompt != "" {
				// #55:项目命令展开后的提示词,走下面的正常提问流程(事件流照记)。
				q = slash.pendingPrompt
				slash.pendingPrompt = ""
			} else {
				continue
			}
		}
		// #44B:! shell 模式(空缓冲行首 !):不问权限直接跑,deny 规则照拒,审计照发。
		// 仅 TTY:非 TTY 管道逐行照读、行为不变是硬验收项,管道里的 !cmd
		// 只是一段给模型的文本,绝不能在本机执行(评审 P0)。
		if shell.enabled && src.IsTTY() {
			if cmd, isShell, repeat := parseShellLine(q, shell.last); isShell {
				if repeat && cmd == "" {
					fmt.Fprintln(scr.writer(), "(还没有可重复的 shell 命令)")
					continue
				}
				res := runShellCommand(cmd, base, rules)
				rec.PermissionDecision(sessions.PermissionDecision{
					Tool: "bang_shell", Action: "execute", Mode: string(gate.Mode()),
					Decision: map[bool]string{true: "deny", false: "allow"}[res.Denied != ""],
					Asked:    false, Answer: "user", Reason: "! shell 用户主动发起", Detail: cmd,
				})
				src.AddHistory(q)
				if !repeat {
					shell.last = cmd
				}
				shown := formatShellResult(res)
				if rs.inAlt() && rs.trans != nil {
					rs.trans.addLine(shown, src.Width())
				} else {
					fmt.Fprintln(scr.writer(), shown)
				}
				continue
			}
		}
		// #44A:@ 引用展开(TTY/管道同一语义):附件正文进消息与事件流,模型收全文。
		userText, _ := expandAtMessage(q, base, uiCfg.AtAttachMax)
		// #51:提问前压入撤销快照;新问清空 redo 栈(队列里的待处理项不受影响)。
		undoStack.push(snapshotRewind(messages, reads, status))
		redoStack = rewindStack{}
		rec.Open(meta, userText) // 首问定文件名并写 session_meta;后续调用是 no-op
		userMsg := llm.Message{
			Role:   "user",
			Blocks: []llm.Block{{Type: llm.BlockText, Text: userText}},
		}
		messages = append(messages, userMsg)
		rec.Message(userMsg) // IR 消息原样内嵌进事件行

		// 对话边界压缩:动手前先瘦身(切点安全,见 history.MaybeCompact)
		history.MaybeCompact(context.Background(), ag.Model, &messages, scr.writer(), rec) // /model 热切跟随(评审 #2)
		// #53 B:压缩后不再 realign 栈顶快照——undo/redo 落 restore 事件(整段
		// 直存),条数跨压缩的错位根源已除;快照保持「提问前」原貌,undo 连同
		// 本问触发的压缩一起回到提问前,语义更真。

		// 每轮动手前按当前档位重建 system prompt(#24):Shift+Tab 换档对模型
		// 同样即时生效。只在 Run 间隙的主 goroutine 写,不与 agent goroutine 竞态。
		ag.System = config.SystemPromptFor(config.Profile(), gate.Mode())
		// 回答另起一行(#25);提示词先落,正文/进度随后流入(打字机)。
		// 同经 Screen(#37):非 TTY 剥色,管道口径不变。
		switch {
		case src.UseBox():
			// 收框序列已自带行分隔(Collapse 光标落在回显下一行)
		case src.IsTTY():
			fmt.Fprint(scr.writer(), "\n") // TTY 无框(paperwhite):补行分隔,无前缀
		default:
			fmt.Fprint(scr.writer(), answerPrefix(line)) // 管道:历史口径
		}
		runCtx, cancel := context.WithCancel(context.Background())
		// 转轮两条路(#38):固定布局 = transcript 块(启停共用 trans 锁);
		// line-mode = 直写屏幕的 \r 清行——绝不走 transcript,转轮帧不会
		// 被记成正文块(矮屏拖大后重放会看到一串残影)。
		var busy *busySpinner
		if rs.inAlt() {
			busy = newAltBusySpinner(rs.trans)
		} else {
			busy = newBusySpinner(scr.writer(), src.IsTTY())
		}
		chrome.busy = busy
		flow.toolSinceText = false // 新一问:上一问的工具批次已经结束
		ttyOut := rs.out()         // 本轮出口快照:transcript 一旦创建就不再替换
		printer := &streamPrinter{
			w: ttyOut, tty: src.IsTTY(), th: statusTheme, busy: busy,
			rich: toolView.enabled(), flow: flow,
		}
		busy.Start()               // 提交即给反馈,别让 GLM 的首次沉默像卡死
		src.ResetPermissionAbort() // 新一轮解封权限问询(上轮 Esc 取消过也恢复)
		src.SetRunning(true)       // 此刻起 Esc = 打断本回合
		done := make(chan agent.RunResult, 1)
		nt.ClearBell("turn") // #46:新一轮允许完成铃
		go func() { done <- ag.RunStream(runCtx, &messages, printer) }()
		var res agent.RunResult
		interrupted := false
		for finished := false; !finished; {
			select {
			case res = <-done:
				cancel()
				finished = true
			case <-src.Interrupts(): // Esc:打断本回合(v3),与 Ctrl-C 同语义
				src.CancelPermission() // 挂起的权限问询按拒绝落地,别让 <-done 永等
				cancel()
				res = <-done
				interrupted = true
				busy.Stop()
				fmt.Fprintln(ttyOut, "\n(本轮已中断,可继续提问)")
				finished = true
			case <-sig: // 干活时按 Ctrl-C:取消本轮,等收尾,对话继续
				src.CancelPermission()
				cancel()
				res = <-done
				interrupted = true
				busy.Stop()
				fmt.Fprintln(ttyOut, "\n(本轮已中断,可继续提问)")
				finished = true
			case <-modeKeys: // 干活中换档照样即时生效(#24):门已切,刷状态行
				status.Mode = permission.NextMode(gate.Mode())
				gate.SetMode(status.Mode)
				refreshBoxStatus()
				printStatus(status)
			case <-resized: // agent 干活时改窗也即时重排(#35)
				rs.resize()
			case <-src.Redraws(): // #41:agent 干活时 Ctrl-L 也重画(草稿/转轮不丢)
				rs.redraw()
			}
		}
		src.SetRunning(false) // 本轮收口:Esc 回到普通编辑语义
		if bx != nil {
			bx.ClearDraft() // 预打字草稿行收掉;parser 缓冲保留,下一轮接回(#38)
		}
		cancel()        // 本轮显式收口,幂等(Review #14:defer 在 for 里一轮堆一个,直到 repl 退出才释放)
		busy.Stop()     // 一轮没出任何内容也别留转轮
		printer.Flush() // 冲出最后一段(中断/失败也冲,已渲染的部分不留半截)
		if !interrupted {
			if res.Streamed && !strings.HasSuffix(res.Answer, "\n") {
				fmt.Fprintln(ttyOut) // 正文已流完,收尾换行
			}
			if !res.Streamed {
				if printer.wroteText {
					fmt.Fprintln(ttyOut) // 流了一半被打断/失败,状态文案另起一行
				}
				if src.IsTTY() {
					fmt.Fprintln(ttyOut, mdrender.Render(res.Answer, statusTheme)) // 非流式整答同走渲染
				} else {
					fmt.Fprintln(ttyOut, res.Answer)
				}
			}
		}
		// 富主题的回合收据(v3.1):逐模型轮次的 TurnStats 已静默,这里在
		// 本问结束后只落一条——滚动区里不再每隔几行插一条 token 账。
		if toolView.enabled() && !interrupted && res.Turns > 0 {
			rs.trans.gap()
			fmt.Fprintln(ttyOut, statusTheme.RenderTurnLine(res.Turns, config.MaxTurns, res.TokensIn, res.TokensOut))
		}
		// 状态行折账(#25):token 会话累计;turn 取当前/上一问的 loop 轮次,
		// 与回合日志 [turn n/20] 同一个数字、同一语义(口径唯一,不再是两套数字)。
		foldRun(&status, res)
		// #51:每问结束追加 rewind 检查点,保证 undo 后再提问/redo 都能被重放正确重建。
		checkpoint()
		refreshBoxStatus()
		printStatus(status)
		nt.Bell("turn") // #46:回合完成响一次(key 去重,下一轮 ClearBell)
		// #44C:回合结束自动消费队头(按序),队列本身不落盘。
		if next, ok := src.DrainQueue(); ok {
			pending = next
		}
	}
}
