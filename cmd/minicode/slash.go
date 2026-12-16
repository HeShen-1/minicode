// slash.go — 内置斜杠命令面(#25 起):slashState 直通 repl 的活局部量,
// runSlash 是内置命令的唯一分发出口(项目自定义命令在末段接进同一张表)。
// 从 main.go 原样拆出,零逻辑改动:main.go 留 CLI 装配与纯辅助函数
// (AGENTS 模块规模:超过 800 行的文件不加新功能,先拆再继续)。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/todos"
	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// ===== 内置 REPL 命令(#25)=====

// slashState 是 /new、/theme、/resume 要摸到的 REPL 会话状态:指针直通 repl
// 的活局部量,/new 在提问入口就地复位,不需要发明第二份状态。
type slashState struct {
	messages      *[]llm.Message           // 跨轮对话历史(模型唯一的记忆;/resume 就地重建)
	rec           *sessions.Recorder       // 会话事件流记录器
	meta          *sessions.Meta           // 下一个会话文件的元信息(StartedAt 定文件名)
	model         string                   // provider 实际模型 id(元信息必须同源)
	modelMeta     *string                  // 同上,指针:/model 热切后 /new 取新值(#33)
	status        *statusbar.State         // 状态行数据(token/turn 计数在这里归零)
	themes        map[string]theme.Theme   // 全部可用主题(/theme 清单与热切)
	base          string                   // 沙箱根(/resume 的路径解析)
	reads         *tools.ReadTracker       // 已读登记簿(/resume 继承 read-before-edit 状态)
	quit          *bool                    // /exit|/quit 置位,REPL 主循环据此退场
	out           io.Writer                // 本地回显(消息/清单/报错;状态行走 printStatus)
	box           *inputBox                // TTY 输入框:/resume 候选子框挂它(#33);非 TTY nil
	refresh       func()                   // 状态行快照刷新(#33 评审:/new、/theme 后立即生效)
	banner        func()                   // TTY 重印横幅(#33:主题切换后顶部标识跟着换)
	src           *lineSource              // 查看器要拿它切 overlay 路由(#33 /status)
	scr           *screen                  // 唯一输出管线(#37):查看器也走它
	layout        *replScreen              // 查看器退出后重画 REPL(#37:进出同一出口)
	info          *theme.BannerInfo        // 状态页数据源(#33)
	statusSt      *statusbar.State         // 同上(别名避撞字段名 status)
	setEffort     func(level string)       // /effort 热切(#33):改 agent opts + 底栏 + 快照
	effort        *string                  // 当前档位(setEffort nil 时直写)
	setModel      func(target string)      // /model 热切(#33):provider 名或裸模型 id
	listModels    func() ([]string, error) // /model 无参候选:当前后端的模型清单(#33)
	doCompact     func()                   // /compact 手动压缩(#33)
	clearQueue    func()                   // #44C:/new 清空忙时消息队列
	setTitle      func()                   // #46:/new、/resume 后刷新终端标题
	tasks         *tools.BackgroundJobs    // #48:后台任务表(/tasks 面板、退出确认)
	undo          func() string            // #51:撤销一问,返回提示文案
	redo          func() string            // #51:重做一问
	doContinue    func() string            // #52:续最近会话
	doFork        func() string            // #52:分叉当前历史
	doInit        func() string            // #54:扫描项目生成 AGENTS.md 模板
	pendingPrompt string                   // #55:项目命令展开后的提示词,由 repl 送进正常对话流
	mcp           *mcp.Manager             // #57:MCP server 面板/预热/停止
}

// resumeInto 就地重建历史会话(--resume 与 /resume 共用一条语义):只重建
// 对话,不重跑工具副作用;read-before-edit 登记从事件流继承(best-effort);
// 重建历史末尾由 sessions.Resume 挂"结果可能过时"提示。
func resumeInto(out io.Writer, messages *[]llm.Message, reads *tools.ReadTracker, base, resumeID string) error {
	msgs, err := sessions.Resume(sessions.Dir(), base, resumeID)
	if err != nil {
		return fmt.Errorf("恢复会话: %w", err)
	}
	*messages = msgs
	feedReads(reads, base, resumeID)
	fmt.Fprintf(out, "已恢复会话 %s:重建 %d 条历史消息;上一会话的工具副作用未重跑。\n", resumeID, len(msgs)-1)
	return nil
}

// runSlash 内置斜杠命令(#25):/new 真开新会话,/help 列清单,未知 /xxx
// 本地报错。斜杠输入一律本地消化,返回 true = 已消化(调用方直接 continue,
// 绝不进对话、绝不发给模型)。
func runSlash(q string, st *slashState) bool {
	switch q {
	case "/init":
		if st.doInit != nil {
			fmt.Fprintln(st.out, st.doInit())
		} else {
			fmt.Fprintln(st.out, "当前环境不支持生成项目指令模板。")
		}
		return true
	case "/new":
		*st.messages = nil // 对话历史清空:模型从此只剩 system prompt
		st.rec.Reset()     // 会话文件复位:下一个问题落进全新 JSONL(新 session_meta)
		*st.meta = sessions.CollectMeta()
		if st.modelMeta != nil { // /model 热切后 /new 取新值(#33);旧调用方无此字段
			st.meta.Model = *st.modelMeta
		} else {
			st.meta.Model = st.model
		}
		resetSessionCounters(st.status)
		if st.clearQueue != nil { // #44C:/new 清空队列(队列不落盘,新会话从头来)
			st.clearQueue()
			fmt.Fprintln(st.out, "消息队列已清空。")
		}
		if st.setTitle != nil { // #46:会话切换刷新标题
			st.setTitle()
		}
		if st.banner != nil {
			st.banner() // #33 反馈:/new = 真正的新开:清屏重印横幅,旧内容进 scrollback
			if st.refresh != nil {
				st.refresh()
			}
		} else if st.refresh != nil {
			st.refresh()
		}
		if st.banner == nil {
			fmt.Fprintln(st.out, "已开启新会话:对话历史已清空,下一个问题落进全新会话文件;token/turn 已归零。")
		}
		printStatus(*st.status) // 状态行立即体现归零
		return true
	case "/clear": // CC 同名命令 = /new(#33 常见命令补齐)
		return runSlash("/new", st)
	case "/model":
		// 模型选择(#33 反馈轮 11:直选模型,不再只列 provider):先问当前
		// 后端要模型清单(/v1/models),拿到就列模型;失败回落 provider 候选。
		if st.box != nil {
			if st.listModels != nil {
				if ids, err := st.listModels(); err == nil && len(ids) > 0 {
					cur := ""
					if st.modelMeta != nil {
						cur = *st.modelMeta
					}
					items := make([]string, 0, len(ids))
					for _, id := range ids {
						if id == cur {
							items = append(items, "● "+id)
							continue
						}
						items = append(items, "  "+id)
					}
					st.box.OpenPicker(items, ids, "/model ")
					return true
				}
			}
			ents := config.ListProviders()
			items := make([]string, 0, len(ents))
			vals := make([]string, 0, len(ents))
			for _, pe := range ents {
				label := pe.Name
				if pe.Model != "" {
					label = pe.Name + " · " + pe.Model
				}
				items = append(items, label)
				vals = append(vals, pe.Name)
			}
			st.box.OpenPicker(items, vals, "/model ")
			return true
		}
		fmt.Fprintf(st.out, "用法:/model <模型 id 或 provider 名>;无参形式需要 TTY。\n")
		return true
	case "/export":
		// 会话导出 markdown(#33 常见命令:CC/Codex/OpenCode 都有)
		path, err := exportMarkdown(st.base, *st.messages)
		if err != nil {
			fmt.Fprintf(st.out, "导出失败: %v\n", err)
			return true
		}
		fmt.Fprintf(st.out, "已导出 %d 条消息 → %s\n", len(*st.messages), path)
		return true
	case "/compact":
		// 手动压缩历史(#33 常见命令):跳过阈值,立刻摘要
		if len(*st.messages) < 2 {
			fmt.Fprintln(st.out, "历史不足 2 条,无需压缩。")
			return true
		}
		if st.doCompact != nil {
			st.doCompact()
		} else {
			fmt.Fprintln(st.out, "当前环境不支持压缩。")
		}
		return true
	case "/help":
		fmt.Fprintln(st.out, "内置命令(以 / 开头的输入都是本地命令,不会发给模型;输入 / 后框内有菜单,Tab 补全):")
		for _, c := range slashCommandList() {
			fmt.Fprintf(st.out, "  %-11s %s\n", c.Name, c.Desc)
		}
		fmt.Fprintln(st.out, "  退出也可:exit / quit,或等待输入时按 Ctrl-C")
		fmt.Fprintln(st.out, "")
		fmt.Fprintln(st.out, "键位(? 面板与框底键位行同源,TTY 下 ? 打开完整面板):")
		for _, l := range helpKeyLines() {
			fmt.Fprintln(st.out, l)
		}
		return true
	case "/sessions":
		// 子框选择(#33):选中即续聊,同 /resume 语义
		resumeFilter = "" // #52:每次打开重置过滤词
		if st.box != nil {
			if rows := sessionPickerRows(); len(rows) > 0 {
				st.box.OpenPicker(rows, sessionPickerIDs(), "/resume ")
				return true
			}
		}
		if err := listSessions(st.out); err != nil {
			fmt.Fprintf(st.out, "会话列表读取失败: %v\n", err)
		}
		return true
	case "/status", "/usage":
		// 全屏面板(#33 反馈:查看才显示、退出不留屏):
		// TTY 进 alt-screen 四 tab 查看器;管道退回文本报表。
		if st.src != nil && st.src.IsTTY() && st.box != nil {
			recs, warns, err := sessions.CollectUsage(sessions.Dir(), config.BaseDir())
			for _, w := range warns {
				fmt.Fprintln(os.Stderr, w)
			}
			if err != nil {
				fmt.Fprintf(st.out, "用量数据读取失败: %v\n", err)
				return true
			}
			tabs := []viewTab{
				{Name: "status", Lines: statusTabLines(*st.info, *st.statusSt, statusTheme.Name)},
				{Name: "usage", Lines: usageTabLines(recs, 30)},
				{Name: "overview", Lines: overviewTabLines(recs, 30)},
				{Name: "models", Lines: modelsTabLines(recs)},
			}
			// #57:MCP 状态进 /status 总览一行(未配置显示"未配置")。
			if st.mcp != nil {
				tabs[2].Lines = append([]string{mcpSummaryLine(st.mcp)}, tabs[2].Lines...)
			}
			initial := 0
			if q == "/usage" {
				initial = 1
			}
			runViewer(st.scr, st.src, tabs, initial)
			// 查看器退出后 REPL 必须自己重画:EndFullscreen 只清屏复位,
			// header/滚动区内容/输入框都在这补(#37 验收:进出走同一对函数)。
			if st.layout != nil {
				st.layout.resumeViewer()
			}
			return true
		}
		if err := runStats(st.out, 30); err != nil { // 非 TTY:文本报表
			fmt.Fprintf(st.out, "统计读取失败: %v\n", err)
		}
		return true
	case "/rename":
		fmt.Fprintln(st.out, "用法:/rename <新名>(≤40 字);原首问摘要降级为次行。")
		return true
	case "/continue", "/fork":
		msg := ""
		if q == "/continue" && st.doContinue != nil {
			msg = st.doContinue()
		} else if q == "/fork" && st.doFork != nil {
			msg = st.doFork()
		}
		if msg != "" {
			fmt.Fprintln(st.out, msg)
		}
		return true
	case "/undo", "/redo":
		msg := ""
		if q == "/undo" && st.undo != nil {
			msg = st.undo()
		} else if q == "/redo" && st.redo != nil {
			msg = st.redo()
		}
		if msg == "" {
			msg = "没有可" + map[bool]string{true: "撤销", false: "重做"}[q == "/undo"] + "的提问。"
		}
		fmt.Fprintln(st.out, msg)
		return true
	case "/mcp":
		// #57:MCP 面板(复用查看器骨架);非 TTY 退化成文本清单。
		if st.mcp == nil {
			fmt.Fprintln(st.out, "MCP 未启用。")
			return true
		}
		if st.src != nil && st.src.IsTTY() && st.scr != nil {
			runMCPViewer(st.scr, st.src, st.mcp)
			if st.layout != nil {
				st.layout.resumeViewer()
			}
			return true
		}
		for _, l := range mcpStatusLines(st.mcp, 0, "") {
			fmt.Fprintln(st.out, l)
		}
		return true
	case "/tasks":
		// #48:后台命令面板(复用 runViewer 的 overlay/全屏进出);k 杀选中、
		// r 刷新。非 TTY 退化成文本列表。
		if st.src != nil && st.src.IsTTY() && st.scr != nil {
			runTasksViewer(st.scr, st.src, st.tasks)
			if st.layout != nil {
				st.layout.resumeViewer()
			}
			return true
		}
		listTasks(st.out, st.tasks)
		return true
	case "/resume":
		// 子框选择(#33):只挂 box 即开——提交路径已收框,loop-top 的
		// DrawPromptBox 会带着子框重新画;Esc 取消,Enter 取 ID。
		resumeFilter = "" // #52:每次打开重置过滤词
		if st.box != nil {
			if rows := sessionPickerRows(); len(rows) > 0 {
				st.box.OpenPicker(rows, sessionPickerIDs(), "/resume ")
				return true
			}
		}
		listSessions(st.out) // 非 TTY/无候选:列出可选,下一步自然是有参
		return true
	case "/exit", "/quit":
		*st.quit = true
		return true
	case "/effort":
		// 思考档位(#33):子框选 off/low/medium/high,热切即改 agent opts;
		// 清单+说明留非 TTY。anthropic 协议映射 thinking_budget(1024/2048/3072)。
		levels := config.ValidEfforts
		if st.box != nil {
			// 横版数轴(#33):强度五档一字排开(off 不上轴,/effort off 关闭),
			// ←→/↑↓ 移动,当前档着色+旋转帧,⏎ 选定。
			st.box.OpenGauge(levels[1:], "/effort ")
			return true
		}
		fmt.Fprintf(st.out, "当前 effort: %s(off=关 thinking;low/medium/high=budget 1024/2048/3072)。/effort <档> 直切。\n", *st.effort)
		return true
	case "/theme":
		// 子框上下选(#33 反馈):名字+一句话,⏎ 即热切;清单打印留非 TTY
		if st.box != nil {
			names := sortedThemeNames(st.themes)
			items := make([]string, 0, len(names))
			for _, n := range names {
				mark := "  "
				if n == statusTheme.Name {
					mark = "▸ "
				}
				items = append(items, mark+n+"  "+st.themes[n].Desc)
			}
			st.box.OpenPicker(items, names, "/theme ")
			return true
		}
		fmt.Fprintf(st.out, "当前主题:%s。可用主题:\n", statusTheme.Name)
		for _, name := range sortedThemeNames(st.themes) {
			t := st.themes[name]
			mark := "  "
			if name == statusTheme.Name {
				mark = "▸ "
			}
			fmt.Fprintf(st.out, "  %s%-12s %s\n", mark, name, t.Desc)
		}
		fmt.Fprintln(st.out, "切换:/theme <名>;自定义:在 .minicode.toml 写 [themes.<名>](base 派生,改哪个字段写哪个字段)。")
		return true
	default:
		if target, ok := strings.CutPrefix(q, "/model "); ok {
			target = strings.TrimSpace(target)
			if st.setModel != nil {
				st.setModel(target)
			} else {
				fmt.Fprintf(st.out, "当前环境不支持切换模型: %s\n", target)
			}
			return true
		}
		if lvl, ok := strings.CutPrefix(q, "/effort "); ok {
			lvl = strings.TrimSpace(lvl)
			valid := false
			for _, v := range config.ValidEfforts {
				if strings.EqualFold(v, lvl) {
					valid, lvl = true, v
					break
				}
			}
			if !valid {
				fmt.Fprintf(st.out, "未知 effort %q(合法: off|low|medium|high)。\n", lvl)
				return true
			}
			if st.setEffort != nil {
				st.setEffort(lvl)
			} else {
				*st.effort = lvl
			}
			fmt.Fprintf(st.out, "effort = %s。\n", lvl)
			return true
		}
		if arg, ok := strings.CutPrefix(q, "/usage "); ok {
			n, err := strconv.Atoi(strings.TrimSpace(arg))
			if err != nil || n < 1 {
				fmt.Fprintf(st.out, "/usage 参数必须是正整数天数,得到 %q。\n", strings.TrimSpace(arg))
				return true
			}
			if err := runStats(st.out, n); err != nil {
				fmt.Fprintf(st.out, "统计读取失败: %v\n", err)
			}
			return true
		}
		if name, ok := strings.CutPrefix(q, "/theme "); ok {
			name = strings.TrimSpace(name)
			t, ok := st.themes[name]
			if !ok {
				// #109：旧内置名需要迁移提示；其他未知名沿用历史字节。
				if theme.IsRemovedBuiltin(name) {
					fmt.Fprintf(st.out, "未知主题 %s。可用主题: %s。\n", name, strings.Join(theme.BuiltinNames(), ", "))
				} else {
					fmt.Fprintf(st.out, "未知主题 %s。/theme 查看可用清单。\n", name)
				}
				return true
			}
			// #108：管道内仍校验主题名，渲染固定走 plain。
			if st.src != nil && !st.src.IsTTY() {
				if name != "plain" {
					fmt.Fprintln(st.out, "交互终端才能切换主题。")
					return true
				}
				t = theme.Plain()
			}
			SetStatusTheme(t)
			if st.banner != nil {
				st.banner() // TTY:清屏重印新主题横幅(#33 反馈:顶部标识跟着换)
				if st.refresh != nil {
					st.refresh() // 状态行换新主题色立即生效
				}
			} else {
				fmt.Fprintf(st.out, "已切换主题:%s(%s)。提示词/状态行即刻生效。\n", t.Name, t.Desc)
				printStatus(*st.status)
			}
			return true
		}
		if arg, ok := strings.CutPrefix(q, "/rename "); ok {
			name := strings.TrimSpace(arg)
			if name == "" {
				fmt.Fprintln(st.out, "用法:/rename <新名>(≤40 字);名字不能为空。")
				return true
			}
			if len([]rune(name)) > 40 {
				fmt.Fprintf(st.out, "会话名不能超过 40 字(当前 %d 字)。\n", len([]rune(name)))
				return true
			}
			if st.rec == nil || st.rec.Path() == "" {
				fmt.Fprintln(st.out, "当前会话尚未开始(先提问再重命名)。")
				return true
			}
			st.rec.Rename(name)
			fmt.Fprintf(st.out, "会话已重命名为「%s」(文件名/id 不变,--resume 照旧)。\n", name)
			return true
		}
		if id, ok := strings.CutPrefix(q, "/resume "); ok {
			id = strings.TrimSpace(id)
			if id == "" {
				listSessions(st.out)
				return true
			}
			if err := resumeInto(st.out, st.messages, st.reads, st.base, id); err != nil {
				fmt.Fprintf(st.out, "%v\n", err)
				return true
			}
			// 计数口径:重建的是历史,不是本场的用量——token/turn 保持现状,
			// 下一个问题的回合从当前计数继续累加(与 /new 的显式归零相区分)。
			if st.setTitle != nil { // #46:会话切换刷新标题
				st.setTitle()
			}
			printStatus(*st.status)
			return true
		}
		// #55:项目自定义命令 —— 展开模板后交给 repl 送进正常对话流,
		// 不是 shell 别名、不另开通道;展开后的消息照常落会话事件流。
		if prompt, ok := customCommandPrompt(q); ok {
			st.pendingPrompt = prompt
			return true
		}
		fmt.Fprintf(st.out, "未知命令 %s(内置命令用 /help 查看;若要正常提问,请不要以 / 开头)。\n", q)
		return true
	}
}

// sortedThemeNames 主题清单的稳定排序(/theme 列表按名字序,内置与自定义混排)。
func sortedThemeNames(themes map[string]theme.Theme) []string {
	names := make([]string, 0, len(themes))
	for n := range themes {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// ===== 会话级命令挂载(#59 拆自 repl.go)=====

// mountSessionCmds 挂会话级命令:undo/redo(#51/#53 B)、/init(#54)、
// /continue 与 /fork(#52/#53 A)。undo 不碰文件系统、不收回权限授权;
// /init 取 ag.Model 而非启动值——/model 热切后 /init 跟随当前后端。
func mountSessionCmds(st *slashState, ag *agent.Agent, todoStore *todos.Store) *rewindCtl {
	rwc := newRewindCtl(st.rec, st.messages, st.reads, st.status, st.refresh)
	st.undo, st.redo = rwc.undo, rwc.redo
	st.doInit = func() string { return runInit(ag.Model, st.base) }
	st.doContinue = func() string {
		id := sessions.Latest(sessions.Dir(), st.base)
		if id == "" {
			return "没有可续的会话。"
		}
		// #65:经 repl 动态出口写,alt 下恢复提示进 transcript 账本,重画不丢。
		if err := resumeInto(st.out, st.messages, st.reads, st.base, id); err != nil {
			return "续聊失败: " + err.Error()
		}
		rwc.reset()
		// #53 A:续写原会话文件(与 --resume 同一语义);失败降级新文件并点名。
		if adoptErr, _ := adoptSession(st.rec, todoStore, st.base, id); adoptErr != nil {
			return "已重建历史,但接管会话文件失败(将另开新文件): " + adoptErr.Error()
		}
		return fmt.Sprintf("已续最近会话 %s(重建 %d 条历史,续写同一文件)。", id, len(*st.messages))
	}
	st.doFork = func() string {
		id, err := st.rec.Fork()
		if err != nil {
			return "分叉失败: " + err.Error()
		}
		return fmt.Sprintf("已分叉为新会话 %s(完整复制事件流,原会话不变);用 minicode --resume %s 继续。", id, id)
	}
	return rwc
}

// slashDeps 是 newSessionSlashState 的全部依赖(#59 拆自 repl.go):闭包要摸
// 的活状态以指针进来,拆分零语义变化——字段名与 repl 侧局部量同名同义。
type slashDeps struct {
	messages  *[]llm.Message
	rec       *sessions.Recorder
	meta      *sessions.Meta
	metaPtr   *sessions.Meta // 已开会话的 meta(热切同步用)
	modelMeta *string        // 主模型名懒取(/model 与 task 同源)
	model     string         // 启动模型 id(仅作初值展示)
	status    *statusbar.State
	themes    map[string]theme.Theme
	base      string
	reads     *tools.ReadTracker
	quit      *bool
	out       io.Writer
	box       *inputBox
	refresh   func()
	effortPtr *string
	ag        *agent.Agent
	sel       config.Selection // 当前 selection 的初值(裸 id 热切落它,评审 #1)
	ctxConf   int              // [ui].context_window(模型热切后重算 ctx 用)
	retries   int              // [agent].api_retries(模型热切后的新 provider 沿用,#63)
	agentCfg  config.AgentSpec // [agent] 配置(/effort 热切时保留 prompt_cache / max_tokens)
	src       *lineSource
	scr       *screen
	layout    *replScreen
	info      *theme.BannerInfo
	nt        *notifier
	tasks     *tools.BackgroundJobs
	mcp       *mcp.Manager
}

// newSessionSlashState 构建 slashState 并挂全部热切闭包(effort/model/compact/
// banner/title/queue)。curSel 是闭包私账:裸模型 id 落「当前」selection,
// 不回写启动值。
func newSessionSlashState(d slashDeps) *slashState {
	curSel := d.sel
	return &slashState{
		messages:  d.messages,
		rec:       d.rec,
		meta:      d.meta,
		model:     d.model,
		modelMeta: d.modelMeta,
		status:    d.status,
		themes:    d.themes,
		base:      d.base,
		reads:     d.reads,
		quit:      d.quit,
		out:       d.out, // 输出后下一次框落位随文流(#33)
		box:       d.box,
		refresh:   d.refresh,
		setEffort: func(level string) { // /effort 热切(#33):agent opts 即时生效
			*d.effortPtr = level
			d.ag.Opts = mergeAgentOpts(config.EffortOptsFor(level), d.agentCfg)
			d.status.Effort = level
			d.refresh()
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
					fmt.Fprintf(d.out, "provider %s 配置错误: %v\n", target, err)
					return
				}
			} else {
				// 裸模型 id:落在「当前」selection 上,不是启动值(评审 #1)
				cs := curSel
				cs.Model = target
				curSel = cs
			}
			nm, err := llm.NewProvider(curSel.Protocol, curSel.Model, curSel.BaseURL, curSel.APIKeyEnv, llm.WithRetries(d.retries))
			if err != nil {
				fmt.Fprintf(d.out, "模型切换失败: %v\n", err)
				return
			}
			d.ag.Model = nm
			d.status.Model = curSel.Model
			d.status.CtxWindow = contextWindowFor(d.status.Model, d.ctxConf) // 上下文随模型走,与 effort 无关
			if tc, ok := d.ag.TurnCompactor.(*history.TurnCompactor); ok {
				tc.SetContextWindow(d.status.CtxWindow)
			}
			*d.modelMeta = curSel.Model
			d.metaPtr.Model = curSel.Model // 已开/将开会话的 meta 同步(评审 #3)
			d.info.Model = curSel.Model    // 横幅/状态页同源(评审 minor)
			d.info.Provider = curSel.Name
			fmt.Fprintf(d.out, "模型已切换: %s(provider=%s)\n", curSel.Model, curSel.Name)
			d.nt.SetTitle(curSel.Model, displayCwd(d.base)) // #46:热切刷新标题
			d.refresh()
		},
		listModels: func() ([]string, error) { // /model 无参候选(#33 反馈轮 11)
			return llm.FetchModelIDs(curSel.Protocol, curSel.BaseURL, curSel.APIKeyEnv)
		},
		doCompact: func() { // /compact(#33):模型摘要替换旧历史
			history.CompactNow(context.Background(), d.ag.Model, d.messages, d.out, d.rec)
		},
		effort:     &d.status.Effort,
		src:        d.src,
		scr:        d.scr,
		layout:     d.layout, // 查看器返回后重画 REPL(#37:viewer 进出与 REPL 同一出口)
		info:       d.info,
		statusSt:   d.status,
		banner:     func() { d.layout.reprintTheme(*d.info) },
		clearQueue: func() { d.src.ClearQueue() },                           // #44C
		setTitle:   func() { d.nt.SetTitle(d.info.Model, d.info.DirShort) }, // #46
		tasks:      d.tasks,                                                 // #48
		mcp:        d.mcp,                                                   // #57
	}
}
