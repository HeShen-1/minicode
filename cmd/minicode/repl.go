// repl.go — REPL 会话主循环(#25 起,持续演进)。
// 从 main.go 拆出:main.go 留 CLI 装配与纯辅助函数,这里只放 repl 会话本体
// (AGENTS 模块规模:超过 800 行的文件不加新功能,先拆再继续)。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/mdrender"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/task"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/todos"
	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// repl 与 eval 走同一条配置路径:LoadSecretEnv(兜底 env)→ config.Load(选 provider)
// → llm.NewProvider(protocol 决定适配器)。密钥只在环境变量里,不落盘。
// 主题配置在 provider 选择之后装载(#108):主题错误
// 与配置错误同待遇——启动即报错点名,绝不静默回落。
func repl(mode permission.Mode, resumeID, themeFlag string) error {
	// 前端装配(#59 拆到 repl_setup.go):终端侧一次装好,失败即返回;
	// close 按拆分前 defer 的 LIFO 顺序还原终端状态。
	fe, err := setupReplFrontend(themeFlag)
	if err != nil {
		return err
	}
	defer fe.close()
	// 装配产物的局部别名:主循环与后续装配沿用原变量名,拆分零语义变化。
	base, sel, model, themes := fe.base, fe.sel, fe.model, fe.themes
	uiCfg, scr, src, rs, bx, nt := fe.uiCfg, fe.scr, fe.src, fe.rs, fe.bx, fe.nt
	lines, modeKeys, picks, sig, resized := fe.lines, fe.modeKeys, fe.picks, fe.sig, fe.resized

	// 权限门(#17):档位来自 --mode,规则来自 [permissions] 配置段,
	// 问询端读同一 stdin(REPL 与工具共享行源);命令 always-allow
	// 永久写项目配置,文件批准仅本会话。EOF = 拒绝,fail-safe。
	rules, err := config.LoadPermissions()
	if err != nil {
		return fmt.Errorf("permissions 配置: %w", err)
	}
	var gate *permission.Gate // 先声明:问询端要读 gate 的档位,构造后才能被引用
	// #65:必须经 lateGateMode(调用时才读门),不能写 gate.Mode 方法值——原因见其注释。
	ask := askDecision(src, lines, lateGateMode(&gate)) // TTY 走模态;管道/评测读行,EOF = 拒绝
	gate = permission.NewGate(mode, rules, ask, config.AppendAllowCommands)
	// read-before-edit 登记簿(#20):活会话由 read_file 喂,resume 时从
	// 事件流继承(feedReads);edit_file 动手前查同一本簿。
	reads := tools.NewReadTracker()
	todoStore := todos.NewStore() // #47:todo 真值(工具写入 → 事件流 + 常驻面板)

	// #48:命令 runner 要在工具装配前建好——它持超时、后台任务表与流式回调。
	// toolView/chrome 也提前到此处:newCommandHooks 必须在 toolset 之前绑到它,
	// 否则 Started 回调拿不到刚落下的运行行。
	toolView := newToolView(nil, src.Width, base)
	toolView.SetTaskProgress(uiCfg.TaskProgress) // #49:[ui].task_progress
	chrome := &replChrome{w: dynamicWriter{get: rs.out}, tool: toolView, clock: &permClock{}}
	src.permObs = chrome // #65:权限问询挂起/落槌 → 工具行换状态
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
		runDiffViewerText(scr, src, req.Diff, req.AbsPath)
	}
	if bx != nil {
		bx.SetPickerPreview("/resume ", sessionPickerPreview) // #52:/resume 选中项 3 行预览
	}
	src.pickerType = func(text string) { // #52:子框内打字即时过滤(只针对 /resume)
		if bx == nil || bx.PickerPrefix() != "/resume " {
			return
		}
		resumeFilter += text
		bx.OpenPicker(sessionPickerRows(), sessionPickerIDs(), "/resume ")
	}
	agentCfg := fe.agentCfg // [agent] 段在前端装配时已解析并校验(模型构造要用 api_retries)
	cmdHooks := newCommandHooks(toolView, nt)
	cmdRunner := tools.NewCommandRunner(
		tools.WithCommandTimeout(time.Duration(agentCfg.CommandTimeoutMS)*time.Millisecond),
		tools.WithCommandHooks(cmdHooks),
		tools.WithInteractiveExtra(agentCfg.InteractiveExtra), // 评审 #17:交互黑名单配置口
	)
	// #65:后台任务完成即注入回合。非 TTY 时 hooks 不挂,注入器也随之关闭
	// (newBgNotifier 的 enabled 条件与 hooks 同步)。
	bgn := newBgNotifier(cmdRunner, agentCfg.BackgroundNotify && src.IsTTY())
	cmdHooks.bgNotify = bgn
	// toolset 工厂(#22):主 registry 与 task 子代理共用同一工厂——工具进工厂,
	// 主会话与子代理两端同享(子代理侧 task 已剔除,禁止嵌套 spawn)。
	toolset := func(gate *permission.Gate) []tools.Tool {
		return toolsetList(base, gate, reads, cmdRunner)
	}
	// #65:子代理的权限门停在启动档位,主门被 Shift+Tab 切走后两扇门档位不同。
	// 子门的问询按子门自己的档位标注「总是允许」的范围——落授权的是子门。
	// 行源与行通道仍和主门共用:子代理的 Ask 照旧冒泡到同一个模态。
	askForChild := func(mode func() permission.Mode) permission.AskFunc {
		return askDecisionFor(src, lines, mode)
	}
	// #64:图片附件。read_file 遇图走注入的读取器(占位文本 + image 块),
	// @ 引用遇图由 expandAtMessage 展开成 image 块;[attachments] 配置口
	// 非法即启动失败(配置即产品,不静默吞)。
	attachCfg, err := config.LoadAttachments()
	if err != nil {
		return fmt.Errorf("attachments 配置: %w", err)
	}
	tools.SetImageReader(makeImageReader(attachCfg))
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
		AskForGate:       askForChild,
		Persist:          config.AppendAllowCommands,
		Toolset:          toolset,
		MainModelGet:     func() llm.LanguageModel { return agRef.Model }, // /model 热切跟随(评审 #2)
		MainModelNameGet: func() string { return *modelPtrMeta },
		SessionsRoot:     sessions.Dir(),
		ParentID:         func() string { return task.SessionID(rec.Path()) },
		Out:              dynamicWriter{get: rs.out},           // #38:子代理进度行落 transcript 块,不旁路 stdout
		Progress:         newTaskProgressBridge(toolView, rec), // #49:嵌套进度块 + 主会话节流事件
		APIRetries:       agentCfg.APIRetries,                  // #63:子代理的具名 provider 与主模型同一套重试策略
	}))
	// #57:MCP server(无配置零开销):启动时发现工具清单注入 prompt,
	// 发现完即停进程;首次调用才真正 spawn(惰性)。
	mcpMgr, mcpTools, err := setupMCP(gate)
	if err != nil {
		return fmt.Errorf("mcp 配置: %w", err)
	}
	parentTools = append(parentTools, mcpTools...)
	reg := tools.NewRegistry(parentTools...)
	meta := sessions.CollectMeta()
	metaPtr := &meta       // /model 热切同步已开会话元信息(#33 评审 #3)
	meta.Model = sel.Model // #15 之后实际用的模型来自 provider 配置,元信息必须同源
	// 进度行统一经 Screen(#37);固定布局下经 transcript 记账(动态出口,
	// 改窗后自然跟随,#38)。replChrome.w 持动态 writer:不再被 resize 原地改。
	// 实时工具行与命令 runner 已在 toolset 装配前建好(见上)。
	ag := &agent.Agent{
		Model:         model,
		System:        config.SystemPromptFor(config.Profile(), mode),
		Tools:         reg,
		MaxTurns:      agentCfg.MaxTurns,                                                                                // [agent].max_turns:缺省 0 = 不限轮;正数 = 到顶后收尾轮总结
		LoopDetection: agentCfg.LoopDetection,                                                                           // #61:重复工具调用检测,缺省开
		ParallelTools: agentCfg.ParallelTools,                                                                           // 读写分离并发执行只读工具批次,缺省开
		Out:           progressOut{chrome: chrome, get: rs.out},                                                         // 状态/中断文案进 transcript 块(#38);进度前先冲出正文(#65)
		Events:        rec,                                                                                              // agent loop 的 turn/message 事件走同一记录器
		TurnCompactor: turnCompactorFor(agentCfg.TurnCompaction, rec, contextWindowFor(sel.Model, uiCfg.ContextWindow)), // #62:轮边界压缩(含真实 token 占比 + 微压缩 + 超窗兜底)
		Steering:      steeringSourceFor(agentCfg.SteerQueue, src),                                                      // 轮边界中途纠偏(缺省关)
		Opts:          mergeAgentOpts(config.GenerateOpts(), agentCfg),                                                  // #18 + #33 + prompt_cache/max_tokens
		Chrome:        chrome,                                                                                           // 进度行按主题着色(热切即时生效)
	}
	agRef = ag // task 子代理懒取当前主模型(#33 评审 #2)
	// 启动横幅 = 主题的第一屏(plain 的 "line" 形态:管道与历史 printf 逐字节
	// 一致,真终端换成吉祥物形态 #31;其余主题 quiet/boot/wordmark/card)。
	// TTY 横幅用短形目录防整行折行(2026-11-18 实机截图:满路径把第三行顶爆)。
	// 输出经单一 Screen 管线(#37):非 TTY 由 colorprofile 剥色。
	// 分派在宿主(#93):card 主题 + TTY 走欢迎卡组件,事实每次渲染现取。
	rs.banner = newBannerFn(base, rec, mcpMgr, uiCfg, src)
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
		// #65:字标只在欢迎态展示;记下块 ID,首问提交后从正文收起,
		// 把行还给滚动区。line-mode 仍直接写屏,历史字节不变。
		banner := rs.bannerLines(bannerInfo)
		rs.trans.writeLines(banner)
		if bx != nil {
			bx.SetBanner(rs.trans.lastIDs(len(banner)))
		}
	} else {
		writeBannerLines(scr.writer(), rs.bannerLines(bannerInfo))
	}
	// 状态行(#24):启动即刷一行;此前提后刷时机不变;回合结束与 Shift+Tab
	// 换档时各刷一次;/new 立即刷归零行(#25)。宽度探测接终端:底栏超宽
	// 从右整段丢弃,绝不折行(折行会撕碎单行底栏的形态)。
	probeStatusWidth = src.Width
	status := statusbar.State{
		Model:    sel.Model,
		Profile:  config.Profile(),
		Mode:     gate.Mode(),
		MaxTurns: ag.MaxTurns,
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
	rs.onResize = refreshBoxStatus // 改窗（含缩至 line-mode 与查看器返回）前同步刷新状态栏宽，防旧宽折行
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
	// effort 动效(#33):思考开启时底栏 effort 段旋转帧(400ms/帧),
	// 框不在场 Redraw 自行 no-op;repl 退出即停。
	if stopTicker := startEffortTicker(bx, effortPtr, src); stopTicker != nil {
		defer stopTicker()
	}
	messages := []llm.Message{}                   // 跨轮历史:模型唯一的记忆
	shell := shellState{enabled: uiCfg.BangShell} // #44B
	quit := false
	if resumeID != "" {
		// --resume(#19):只重建对话,不重跑工具副作用(与 /resume 同一条语义)。
		// #65:经动态出口写(每次 Write 重新解析),恢复提示在字标收起、
		// 改窗、Ctrl+O / [ 切到 line-mode 后都落当前出口。
		if err := resumeInto(rs.dynamicOut(), &messages, reads, base, resumeID); err != nil {
			return err
		}
		// #53 A:续写原会话文件——新事件追加进去,真相不分裂成两个 JSONL;
		// #47:todo 面板状态随事件流恢复(静默 Load,不重写事件流)。
		adoptErr, todoLoaded := adoptSession(rec, todoStore, base, resumeID)
		if adoptErr != nil {
			fmt.Fprintf(scr.writer(), "警告: 接管会话文件失败(%v),新对话将另开新文件\n", adoptErr)
		}
		if todoLoaded && rs.inAlt() {
			rs.drawHeader()
		}
	}

	// 内置斜杠命令(#25):指针直通 repl 的活局部量,/new 在提问入口就地复位。
	// #65:rs.out() 只是启动瞬间快照;斜杠命令是长寿命 writer,必须走
	// dynamicOut() 每写一次重新解析,否则 [ / Ctrl+O 转 line-mode 后
	// /help、/resume 仍往旧 transcript 输出。
	cmdOut := io.Writer(rs.dynamicOut()) // 斜杠命令输出并入单一管线(#37)
	// slashState 构造与热切闭包(#59 拆到 slash.go:newSessionSlashState)。
	slash := newSessionSlashState(slashDeps{
		messages:  &messages,
		rec:       rec,
		meta:      &meta,
		metaPtr:   metaPtr,
		modelMeta: modelPtrMeta,
		model:     sel.Model,
		status:    &status,
		themes:    themes,
		base:      base,
		reads:     reads,
		quit:      &quit,
		out:       cmdOut,
		box:       bx,
		refresh:   refreshBoxStatus,
		effortPtr: effortPtr,
		ag:        ag,
		sel:       sel,
		ctxConf:   ctxConfigured,
		retries:   agentCfg.APIRetries,
		agentCfg:  agentCfg,
		src:       src,
		scr:       scr,
		layout:    rs,
		info:      &bannerInfo,
		nt:        nt,
		tasks:     cmdRunner.Background(),
		mcp:       mcpMgr,
	})

	// #55:项目命令启动期先校验一次(非法配置点名报错,绝不静默);之后每问 lazy 重读。
	if err := reloadCustomCommands(base); err != nil {
		return fmt.Errorf("自定义命令配置: %w", err)
	}
	customCmdWarned := false

	// #65 组合:`[` 灌回 scrollback 时的终端几何。SIGWINCH 只是「去查尺寸」的
	// 提示:迟到的同批通知若查回来还是这个尺寸,不该把行式会话重画回固定布局;
	// 尺寸真的变了才按原契约重排。不靠延时,也不吞掉通知。
	var scrollbackSize struct{ w, h int }
	hasScrollbackSize := false
	// `[` 刚灌回全文的那一轮不画输入框:任何框/状态行都会盖住刚灌回来的
	// 尾部(下一按键自然会重画,行式输入照常用)。
	skipPromptOnce := false
	markScrollback := func() {
		if w, h, err := src.Size(); err == nil {
			scrollbackSize.w, scrollbackSize.h = w, h
			hasScrollbackSize = true
		}
	}

	// 会话级命令挂载(#59 拆到 slash.go:mountSessionCmds)。
	rwc := mountSessionCmds(slash, ag, todoStore)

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
	var bgPending string // #65:待注入的后台任务结果;回合中收到时先攒着,收口后作为下一问
	for {
		var line string
		injected := false
		if bgPending != "" { // #65:后台任务完成注入优先于消息队列
			line, bgPending, injected = bgPending, "", true
		} else if pending != "" { // #44C:回合结束自动取队头作为下一问,跳过等输入
			line, pending = pending, ""
			src.EchoQueued(line) // #65:发出去的这一刻才回显(入队时不回显,免得排在上一问的回答中间)
		} else {
			// 回到等输入态只从这一个出口重绘(Review #12/#13)。框形态(#31)
			// 走 DrawPromptBox(自带主题快照与光标控制,写经单一 Screen,#37);
			// 行形态的主题化提示词也经 Screen:非 TTY 剥色,
			// plain 本就无色、逐字节不变。
			if skipPromptOnce { // `[` 之后这一轮不画框,保住刚灌回的全文尾部
				skipPromptOnce = false
			} else if src.UseBox() {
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
			case <-bgn.C(): // #65:后台任务完成即注入:结果作为下一问,不等用户发消息
				if msg, ok := bgn.take(); ok {
					line, injected = msg, true
				} else {
					continue
				}
			case <-sig:
				src.ClearBox() // 等待输入时 Ctrl-C:框退场不留残影
				fmt.Fprintln(scr.writer(), "\n(已中断退出)")
				exitWithTasks()
				return nil
			case <-resized: // 改窗:重算几何/滚动区/折行/输入框(#35)
				if hasScrollbackSize { // #65:同一尺寸的迟到通知不算新缩放
					if w, h, err := src.Size(); err == nil && w == scrollbackSize.w && h == scrollbackSize.h {
						continue
					}
					hasScrollbackSize = false // 尺寸真的变了:以下照常按新几何重排
				}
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
					select {
					case <-src.Scrollbacks(): // `[`:全文已灌回主屏,别再补画固定布局
						markScrollback()
						skipPromptOnce = true
						rs.leaveAlt()
					default:
						rs.resumeViewer()
					}
				}
				continue
			case <-src.Scrollbacks(): // #43:[ 之后会话转 line-mode
				markScrollback()
				skipPromptOnce = true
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
		if !injected && src.IsTTY() && (q == "?" || q == "？") {
			// 交互终端里单独提交 ? / 全角 ？ 视作打开键位面板，避免误发给模型白耗 token。
			runKeyPanel(scr, src)
			rs.resumeViewer()
			continue
		}
		if info, err := os.Stat(q); !injected && err == nil && !info.IsDir() && !strings.ContainsAny(q, " \t") {
			// 用户粘贴了存在的文件路径(如 /home/u/x/a.go):当斜杠命令只会报错,转成 @引用交给模型。
			q = "@" + q
		} else if !injected && strings.HasPrefix(q, "/") { // 斜杠一律本地消化,绝不直接发给模型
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
		if !injected && shell.enabled && src.IsTTY() {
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
					// formatShellResult 含多行（输出 + "→ exit N"）；按行入账，避免重绘后后续行丢失。
					rs.trans.writeLines(strings.Split(shown, "\n"))
				} else {
					fmt.Fprintln(scr.writer(), shown)
				}
				continue
			}
		}
		// #44A:@ 引用展开(TTY/管道同一语义):附件正文进消息与事件流,模型收全文。
		// #64:@ 引用指向图片时,消息里留占位文本,图片作为 image 块随 user 消息发出。
		var userText string
		var atts []atAttachment
		if injected { // #65:系统注入原样进历史,不走 @ 展开(输出里的 @ 会被误当引用)
			userText = q
		} else {
			userText, atts = expandAtMessageCfg(q, base, uiCfg.AtAttachMax, atImageLoader(attachCfg))
		}
		var imageBlocks []llm.Block
		for _, a := range atts {
			if a.Image != nil {
				imageBlocks = append(imageBlocks, llm.Block{Type: llm.BlockImage, Text: a.Content, Image: a.Image})
			}
		}
		// #51:提问前压入撤销快照;新问清空 redo 栈(队列里的待处理项不受影响)。
		rwc.push()
		rec.Open(meta, userText) // 首问定文件名并写 session_meta;后续调用是 no-op
		userMsg := llm.Message{Role: "user", Blocks: append([]llm.Block{{Type: llm.BlockText, Text: userText}}, imageBlocks...)}
		messages = append(messages, userMsg)
		rec.Message(userMsg) // IR 消息原样内嵌进事件行

		// 对话边界压缩:动手前先瘦身(切点安全,见 history.MaybeCompact)
		// 压缩提示走 transcript 的动态出口(#65):直写屏幕会顺着光标落进输入框,
		// 下一次框重画就没了,回看里也找不到。非 TTY 的出口仍是屏幕,字节不变。
		history.MaybeCompact(context.Background(), ag.Model, &messages, rs.dynamicOut(), rec) // /model 热切跟随(评审 #2)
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
			fmt.Fprint(scr.writer(), "\n") // TTY 无框主题:补行分隔,无前缀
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
		if rs.inAlt() { // #65 流式首段:固定布局下正文边到边画,不等整段到齐
			printer.trans, printer.fixed, printer.width = rs.trans, rs.inAlt, src.Width
		}
		if !rs.inAlt() {
			// line-mode 的预打字是裸回显,就落在转轮那一行;用户一打字转轮让位。
			busy.hold = func() bool { return src.Current() != "" }
		}
		chrome.flush = printer.Flush // 进度行/工具行落屏前先冲出正文(#65)
		busy.Start()                 // 提交即给反馈,别让 GLM 的首次沉默像卡死
		src.ResetPermissionAbort()   // 新一轮解封权限问询(上轮 Esc 取消过也恢复)
		src.SetRunning(true)         // 此刻起 Esc = 打断本回合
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
				printer.Flush() // #65:已到的那半段先落屏,中断提示排在它后面
				busy.Stop()
				fmt.Fprintln(ttyOut, "\n(本轮已中断,可继续提问)")
				finished = true
			case <-bgn.C(): // #65:后台任务完成:不打断当前回合,记下待注入,收口后作为下一问
				if msg, ok := bgn.take(); ok {
					bgPending = msg
				}
			case <-sig: // 干活时按 Ctrl-C:取消本轮,等收尾,对话继续
				src.CancelPermission()
				cancel()
				res = <-done
				interrupted = true
				printer.Flush() // #65:同上,半段在前、提示在后
				busy.Stop()
				fmt.Fprintln(ttyOut, "\n(本轮已中断,可继续提问)")
				finished = true
			case <-modeKeys: // 干活中换档照样即时生效(#24):门已切,刷状态行
				next := permission.NextMode(gate.Mode())
				if next == permission.ModePlan { // 与空闲分支同款:记住进 plan 前的档位
					prePlanMode = gate.Mode()
				}
				status.Mode = next
				gate.SetMode(status.Mode)
				refreshBoxStatus()
				printStatus(status)
				if src.permissionPending() { // 权限模态开着:按新档位重画(会话级/持久化提示随之变)
					src.RefreshPermission()
				}
			case <-resized: // agent 干活时改窗也即时重排(#35)
				rs.resize()
			case <-src.Redraws(): // #41:agent 干活时 Ctrl-L 也重画(草稿/转轮不丢)
				rs.redraw()
			}
		}
		src.SetRunning(false) // 本轮收口:Esc 回到普通编辑语义
		toolView.endExploration()
		chrome.flush = nil // agent goroutine 已退出;本轮的 printer 不再被进度出口引用
		// #65:回合最后一刻到达的完成信号(收口 select 已退出)在此兑现。
		if bgPending == "" {
			if msg, ok := bgn.take(); ok {
				bgPending = msg
			}
		}
		if bx != nil {
			bx.ClearDraft() // 预打字草稿行收掉;parser 缓冲保留,下一轮接回(#38)
		}
		cancel()        // 本轮显式收口,幂等(Review #14:defer 在 for 里一轮堆一个,直到 repl 退出才释放)
		busy.Stop()     // 一轮没出任何内容也别留转轮
		printer.Flush() // 冲出最后一段(中断/失败也冲,已渲染的部分不留半截)
		if !interrupted {
			if res.Streamed && !strings.HasSuffix(res.Answer, "\n") && !src.IsTTY() {
				fmt.Fprintln(ttyOut) // 管道:正文流完的收尾换行。TTY 下 agent 的回合分隔
				// 已经落在冲出的正文之后(progressOut,#65),再补就成了两个空行
			}
			if !res.Streamed {
				if printer.wroteText {
					fmt.Fprintln(ttyOut) // 流了一半被打断/失败,状态文案另起一行
				}
				if src.IsTTY() {
					fmt.Fprintln(ttyOut, mdrender.RenderWidth(res.Answer, statusTheme, src.Width())) // 非流式整答同走渲染
				} else {
					fmt.Fprintln(ttyOut, res.Answer)
				}
			}
			if res.TurnLimit {
				// 收尾总结 ≠ 任务完成:由 harness 如实点名上限,不指望模型自述(同中断文案的出口)
				fmt.Fprintf(ttyOut, "\n%s\n", turnLimitNote(ag.MaxTurns))
			}
			if res.LoopDetected {
				// #61:与 turnLimitNote 同一出口;只在这一种情况多出这一行
				fmt.Fprintf(ttyOut, "\n%s\n", loopDetectedNote())
			}
			if res.Compacted {
				// #62:一问之内瘦过身,由 harness 点名(对话边界的压缩行走 scr.writer,同一口径)
				fmt.Fprintf(ttyOut, "\n%s\n", turnCompactedNote())
			}
			if res.Truncated {
				fmt.Fprintf(ttyOut, "\n%s\n", truncatedNote())
			}
		}
		// 富主题的回合收据(v3.1):逐模型轮次的 TurnStats 已静默,这里在
		// 本问结束后只落一条——滚动区里不再每隔几行插一条 token 账。
		if toolView.enabled() && !interrupted && res.Turns > 0 {
			rs.trans.gap()
			fmt.Fprintln(ttyOut, statusTheme.RenderTurnLine(res.Turns, ag.MaxTurns, res.TokensIn, res.TokensOut))
		}
		// 状态行折账(#25):token 会话累计;turn 取当前/上一问的 loop 轮次,
		// 与回合日志同一个数字、同一语义(口径唯一,不再是两套数字)。
		foldRun(&status, res)
		// #51:每问结束追加 rewind 检查点,保证 undo 后再提问/redo 都能被重放正确重建。
		rwc.checkpoint()
		refreshBoxStatus()
		printStatus(status)
		nt.Bell("turn") // #46:回合完成响一次(key 去重,下一轮 ClearBell)
		// #44C:回合结束自动消费队头(按序),队列本身不落盘。
		if bgPending == "" {
			if next, ok := src.DrainQueue(); ok {
				pending = next
			}
		}
	}
}
