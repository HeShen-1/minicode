// minicode 入口:cobra REPL + eval 子命令。
// Ctrl-C 语义照 Python 版:等输入时按下 = 退出;agent 干活时按下 = 中断本轮,历史保留。
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/eval"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/mdrender"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tools"
)

func main() {
	root := &cobra.Command{
		Use:   "minicode",
		Short: "个人 CLI code agent(单用户,GLM 中转)",
		RunE: func(cmd *cobra.Command, args []string) error {
			modeFlag, _ := cmd.Flags().GetString("mode")
			mode, err := permission.ParseMode(modeFlag)
			if err != nil {
				return err
			}
			resumeID, _ := cmd.Flags().GetString("resume")
			continueFlag, _ := cmd.Flags().GetBool("continue")
			if continueFlag && resumeID == "" { // #52:-c 续本项目最近会话
				resumeID = sessions.Latest(sessions.Dir(), config.BaseDir())
				if resumeID == "" {
					fmt.Fprintln(os.Stderr, "没有可续的会话,开新会话。")
				}
			}
			themeFlag, _ := cmd.Flags().GetString("theme")
			return repl(mode, resumeID, themeFlag)
		},
	}
	root.Flags().String("mode", "default", "权限档位: default|work|plan|yolo")
	root.Flags().StringP("resume", "r", "", "恢复历史会话(id 见 minicode sessions,可用唯一前缀)")
	root.Flags().BoolP("continue", "c", false, "续本项目最近会话(同 REPL /continue)")
	root.Flags().String("theme", "", "主题: plain|phosphor|paperwhite|spectrum|自定义名(覆盖 .minicode.toml 的 theme 键)")
	root.AddCommand(&cobra.Command{
		Use:   "eval",
		Short: "跑 10 任务评测集(改完 prompt/代码后回归)",
		RunE: func(*cobra.Command, []string) error {
			return eval.Run(os.Stdout)
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "sessions",
		Short: "列出本项目的历史会话(新 → 旧;id 列喂给 --resume)",
		RunE: func(*cobra.Command, []string) error {
			return listSessions(os.Stdout)
		},
	})
	statsCmd := &cobra.Command{
		Use:   "stats",
		Short: "统计本项目最近 N 天的使用量(会话数/token,只读;--days 调窗口)",
		RunE: func(cmd *cobra.Command, args []string) error {
			days, _ := cmd.Flags().GetInt("days")
			return runStats(os.Stdout, days)
		},
	}
	statsCmd.Flags().Int("days", 30, "统计最近多少个自然日(含今天)")
	root.AddCommand(statsCmd)
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}

// streamPrinter 是 REPL 的打字机渲染口(#23 + 实机反馈"markdown 未渲染"):
// TTY 路径按段落缓冲,整段经 mdrender 渲染后落屏(标题/列表/行内码有形态,
// 又不重排已流出屏幕的行——行式终端收不回);管道路径原文直通,逐字节
// 保持历史行为。thinking 一段只渲染一次暗色占位行,内容不展开。
type streamPrinter struct {
	w         io.Writer
	wroteText bool            // 本轮是否已流出正文(REPL 据此决定状态文案前是否补换行)
	inThink   bool            // 当前思考段占位是否已渲染(每段一次,正文到来复位)
	tty       bool            // TTY:段落缓冲 + markdown 渲染;管道:直通
	th        theme.Theme     // 本轮主题快照(热切在下一轮生效)
	pend      []string        // 已完整的段落行
	cur       strings.Builder // 当前未完行
	inFence   bool            // 围栏码块内:空行是内容不是段落边界
	busy      *busySpinner    // 首段内容到来时收掉"思考中"转轮(可 nil:管道/测试)
	rich      bool            // alt-screen + 非 plain:工具批次后与正文之间留空行
	flow      *turnFlow       // 与工具行共享的回合流状态(可 nil)
}

// turnFlow 记录同一回合里「工具行之后还没出现过正文」,供 streamPrinter
// 在正文/思考行前补分块空行。ToolStarted/ToolCalled 与流式打印都在 agent
// 同一条流式 goroutine 里串行调用,标志只做一次性分块判断。
type turnFlow struct {
	toolSinceText bool
}

func (p *streamPrinter) gapAfterTools() {
	if !p.rich || p.flow == nil || !p.flow.toolSinceText {
		return
	}
	p.flow.toolSinceText = false
	fmt.Fprintln(p.w)
}

func (p *streamPrinter) stopBusy() {
	if p.busy != nil {
		p.busy.Stop()
	}
}

func (p *streamPrinter) TextDelta(s string) {
	p.stopBusy()
	p.wroteText = true
	p.inThink = false
	if !p.tty {
		fmt.Fprint(p.w, s)
		return
	}
	p.gapAfterTools() // 工具批次结束后的第一段正文另起一块(富主题)
	p.cur.WriteString(s)
	for {
		str := p.cur.String()
		nl := strings.IndexByte(str, '\n')
		if nl < 0 {
			break
		}
		line := str[:nl]
		p.cur.Reset()
		p.cur.WriteString(str[nl+1:])
		p.lineDone(line)
	}
}

// lineDone 一行到齐:码块内累积;空行冲段落;其余入段落缓冲。
func (p *streamPrinter) lineDone(line string) {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "```") {
		p.inFence = !p.inFence
		p.pend = append(p.pend, line)
		return
	}
	if p.inFence || trimmed != "" {
		p.pend = append(p.pend, line)
		return
	}
	p.flushPara()
}

// flushPara 把缓冲中的整段渲染落屏(空缓冲 = no-op)。
func (p *streamPrinter) flushPara() {
	if len(p.pend) == 0 {
		return
	}
	block := strings.Join(p.pend, "\n")
	p.pend = nil
	fmt.Fprintln(p.w, mdrender.Render(block, p.th))
}

// Flush 收尾:流完/中断后冲出未完的段与半行。幂等;管道路径恒 no-op。
func (p *streamPrinter) Flush() {
	if !p.tty {
		return
	}
	p.flushPara()
	if rest := p.cur.String(); rest != "" {
		p.cur.Reset()
		fmt.Fprintln(p.w, mdrender.Render(rest, p.th))
	}
}

func (p *streamPrinter) ThinkingDelta(string) {
	p.stopBusy()
	if p.inThink {
		return
	}
	p.inThink = true
	p.gapAfterTools() // 工具结果后的思考行也另起一块
	fmt.Fprint(p.w, p.th.RenderThinking()+"\n")
}

// replChrome 是 agent 进度行的主题渲染器(主题系统):工具/回合行按当前
// 主题着色。w 是动态出口(经 Screen 的 colorprofile 降级,固定布局下再套
// transcript 记账,#37/#38)。热切主题(/theme)后无需通知:每次渲染都读
// statusTheme 当下值。w 为 nil 是零值兜底(测试/历史路径),生产恒注入。
type replChrome struct {
	w    io.Writer
	busy *busySpinner // 工具行落到前收掉转轮(可 nil)
	tool *toolView    // alt-screen 实时工具行(v3);nil = 历史路径
	flow *turnFlow    // 工具行 → 正文的分块状态(可 nil)
}

func (c replChrome) out() io.Writer {
	if c.w != nil {
		return c.w
	}
	return lipgloss.Writer
}

// ToolStarted 工具开始执行(v3):alt-screen 非 plain 主题先落运行行。
// 只有运行行真的落屏才提前收转轮;line-mode/plain 保持「完成时才收」的历史节奏。
// OSC 8 链接化只在渲染边界做(toolview 内部),入参 map 保持原样——
// snapshot 要拿原始 path 做 os.Stat,diff 数据链不能被转义序列污染(评审修复)。
func (c replChrome) ToolStarted(name string, input map[string]any) {
	if c.tool != nil && c.tool.Start(name, input) {
		if c.flow != nil {
			c.flow.toolSinceText = true
		}
		if c.busy != nil {
			c.busy.Stop()
		}
	}
}

// ToolOutput 完整输出给展开明细用(v3);历史路径 no-op。
func (c replChrome) ToolOutput(name, output string) {
	if c.tool != nil {
		c.tool.Output(name, output)
	}
}

func (c replChrome) ToolCalled(name string, input map[string]any, preview string, isErr bool, duration time.Duration) {
	if c.busy != nil {
		c.busy.Stop()
	}
	if c.tool != nil && c.tool.Finish(name, input, preview, isErr, duration) {
		if c.flow != nil {
			c.flow.toolSinceText = true
		}
		return // 实时行已原地收口,不再补打一行
	}
	line := statusTheme.RenderToolLine(name, linkToolInput(input), linkifyPaths(preview), isErr, duration) // #46
	fmt.Fprintln(c.out(), line)
}

// TurnStats 回合统计。富主题(alt-screen + 非 plain)不在每个模型轮次里插一行,
// 由 repl 在本问结束时统一落一条;plain/line-mode 保持历史逐轮输出。
func (c replChrome) TurnStats(turn, max, in, out int) {
	if c.tool != nil && c.tool.enabled() {
		return
	}
	fmt.Fprintln(c.out(), statusTheme.RenderTurnLine(turn, max, in, out))
}

// contextWindowFor 解析状态行的 ctx 窗口:显式配置优先,否则按当前模型取
// 支持的最大值(GLM = 1M)。与 effort 完全无关——选思考程度不改上下文窗口。
func contextWindowFor(model string, configured int) int {
	if configured > 0 {
		return configured
	}
	return config.ContextWindowFor(model)
}

// listSessions 会话列表:sessions 子命令的输出。一行 = 时间 + id + 首问摘要,
// 时间与摘要取自文件内 session_meta / 首条 user 消息(真值),不信任文件名。
// resumeFilter #52:/resume 子框内输入的过滤词(前缀 + fuzzy)。
var resumeFilter string

// sessionPicker /resume 候选行 + 同序 ID + 每项 3 行预览(#52):一次解析避免错位。
func sessionPicker() (rows, ids []string, previews [][]string) {
	all, _ := sessions.List(sessions.Dir(), config.BaseDir())
	filtered := sessions.Filter(all, resumeFilter)
	rows, ids, previews = make([]string, 0, len(filtered)), make([]string, 0, len(filtered)), make([][]string, 0, len(filtered))
	for _, r := range filtered {
		ts := r.StartedAt.Format("01-02 15:04")
		if r.StartedAt.IsZero() {
			ts = "-----"
		}
		shown := r.Summary
		if r.Name != "" { // #58:重命名优先,原首问由 Preview 次行呈现
			shown = r.Name
		}
		rows = append(rows, ts+"  "+displaySummary(shown))
		ids = append(ids, r.ID)
		previews = append(previews, sessions.Preview(sessions.Dir(), config.BaseDir(), r.ID))
	}
	return
}

func sessionPickerRows() []string {
	rows, _, _ := sessionPicker()
	return rows
}

func sessionPickerIDs() []string {
	_, ids, _ := sessionPicker()
	return ids
}

func sessionPickerPreview(sel int) []string {
	_, _, previews := sessionPicker()
	if sel >= 0 && sel < len(previews) {
		return previews[sel]
	}
	return nil
}

// exportMarkdown 会话导出为 markdown 文件(/export,#33):角色分节,
// 工具调用渲染成代码块;落在沙箱根下,文件名带时间戳。
func exportMarkdown(base string, messages []llm.Message) (string, error) {
	var sb strings.Builder
	for _, m := range messages {
		who := "用户"
		if m.Role == "assistant" {
			who = "助手"
		}
		for _, b := range m.Blocks {
			switch b.Type {
			case llm.BlockText:
				fmt.Fprintf(&sb, "## %s\n\n%s\n\n", who, b.Text)
			case llm.BlockToolCall:
				fmt.Fprintf(&sb, "## %s(工具调用)\n\n```json\n{\"tool\": %q, \"input\": %v}\n```\n\n", who, b.Name, b.Input)
			case llm.BlockToolResult:
				fmt.Fprintf(&sb, "## 工具结果\n\n```\n%s\n```\n\n", b.Text)
			}
		}
	}
	name := fmt.Sprintf("minicode-export-%s.md", time.Now().Format("20060102-150405"))
	path := filepath.Join(base, name)
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func listSessions(out io.Writer) error {
	rows, err := sessions.List(sessions.Dir(), config.BaseDir())
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "本项目还没有历史会话(正常聊一场就有了)。")
		return nil
	}
	for _, r := range rows {
		ts := r.StartedAt.Format("2006-01-02 15:04:05")
		if r.StartedAt.IsZero() {
			ts = "-"
		}
		shown := r.Summary
		if r.Name != "" { // #58:重命名优先显示
			shown = r.Name
		}
		fmt.Fprintf(out, "%s  %s  %s\n", ts, r.ID, displaySummary(shown))
		if r.Name != "" { // 原首问降级为次行
			fmt.Fprintf(out, "    (原首问: %s)\n", displaySummary(r.Summary))
		}
	}
	return nil
}

// displaySummary 摘要限长显示(#26):超过 40 rune 截断加 …。
// 只限显示层,List 返回的数据不截断;完整首问在会话文件本体里。
func displaySummary(s string) string {
	const max = 40
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max]) + "…"
}

// toolsetList REPL 的工具集清单(#22 改造:原 newToolRegistry 返回切片,
// 主 registry 与 task 子代理工厂共用):read / write / edit / run_command + glob / grep。
// edit_file(#20)与 write_file 同走权限门(Action=write);read_file
// 是喂簿版——读成功即登记,edit_file 据此强制 read-before-edit。
// glob/grep(#21)只读,所有权限档自动放行。
// eval 保持自己的注册表,不带 edit_file 与登记簿。
func toolsetList(base string, gate *permission.Gate, reads *tools.ReadTracker, cmd *tools.CommandRunner) []tools.Tool {
	return []tools.Tool{
		tools.NewReadFileTracked(base, gate, reads),
		tools.NewWriteFile(base, gate),
		tools.NewEditFile(base, gate, reads),
		cmd.NewTool(base, gate),   // #48:runner 持超时/后台表/流式回调
		tools.NewGlob(base, gate), // 检索两件套(#21):只读档自动放行
		tools.NewGrep(base, gate),
	}
}

// newToolRegistry 主会话 registry(toolsetList 的注册表形态,兼容既有调用方)。
func newToolRegistry(base string, gate *permission.Gate, reads *tools.ReadTracker) *tools.Registry {
	return tools.NewRegistry(toolsetList(base, gate, reads, tools.NewCommandRunner())...)
}

// feedReads 从会话事件流重建 read-before-edit 状态(#20):原会话 read_file
// 过的文件,resume 后依然算"已读"。sessions.ReadPaths 出事件流里的原始
// path,这里按同一 resolve 规则归一成绝对路径登记。best-effort:找不到
// 会话文件或条目解不开就跳过——最坏结果是被 edit_file 要求重新 read,
// 方向安全,不打断 resume。
func feedReads(reads *tools.ReadTracker, base, resumeID string) {
	path, err := sessions.ResolvePath(sessions.Dir(), base, resumeID)
	if err != nil {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	hits, err := sessions.ReadPaths(f)
	if err != nil {
		return
	}
	for raw := range hits {
		if abs, err := tools.ResolveIn(base, raw); err == nil {
			reads.Mark(abs)
		}
	}
}

// replPrompt REPL 的提示行 = 提示词 + 当前编辑缓冲。每次回到等输入态都从这
// 一个出口重绘(单一事实来源,Review #12):Shift+Tab 换档分支不再自己打印,
// 修掉"重绘后又双打一遍提示"的画面错位;回合结束后同样带出缓冲,干活期间
// 预打的字不再从画面上消失但留在缓冲里(Review #13)。非交互路径缓冲恒空,
// 输出与历史提示逐字节一致。
func replPrompt(src *lineSource) string {
	return "\n" + statusTheme.RenderPrompt() + styleChipLabels(src.Current(), statusTheme)
}

// answerPrefix 回答开始前的 "agent> " 前缀(#25):TTY 的 Enter 不回显换行,
// 直接落 "agent> " 会粘在已键入文字后("> helloagent>")。提交行不带换行尾
// 时补一个行分隔;多行粘贴自带换行尾时不再补,避免回答前多出空行。
// 前缀取自当前主题(plain = "agent> ";纸白/光谱 = 空,正文直接开始)。
func answerPrefix(line string) string {
	if strings.HasSuffix(line, "\n") {
		return statusTheme.RenderAnswer()
	}
	return "\n" + statusTheme.RenderAnswer()
}

// ===== 内置 REPL 命令(#25)=====

// slashState 是 /new、/theme、/resume 要摸到的 REPL 会话状态:指针直通 repl
// 的活局部量,/new 在提问入口就地复位,不需要发明第二份状态。
type slashState struct {
	messages   *[]llm.Message           // 跨轮对话历史(模型唯一的记忆;/resume 就地重建)
	rec        *sessions.Recorder       // 会话事件流记录器
	meta       *sessions.Meta           // 下一个会话文件的元信息(StartedAt 定文件名)
	model      string                   // provider 实际模型 id(元信息必须同源)
	modelMeta  *string                  // 同上,指针:/model 热切后 /new 取新值(#33)
	status     *statusState             // 状态行数据(token/turn 计数在这里归零)
	themes     map[string]theme.Theme   // 全部可用主题(/theme 清单与热切)
	base       string                   // 沙箱根(/resume 的路径解析)
	reads      *tools.ReadTracker       // 已读登记簿(/resume 继承 read-before-edit 状态)
	quit       *bool                    // /exit|/quit 置位,REPL 主循环据此退场
	out        io.Writer                // 本地回显(消息/清单/报错;状态行走 printStatus)
	box        *inputBox                // TTY 输入框:/resume 候选子框挂它(#33);非 TTY nil
	refresh    func()                   // 状态行快照刷新(#33 评审:/new、/theme 后立即生效)
	banner     func()                   // TTY 重印横幅(#33:主题切换后顶部标识跟着换)
	src        *lineSource              // 查看器要拿它切 overlay 路由(#33 /status)
	scr        *screen                  // 唯一输出管线(#37):查看器也走它
	layout     *replScreen              // 查看器退出后重画 REPL(#37:进出同一出口)
	info       *theme.BannerInfo        // 状态页数据源(#33)
	statusSt   *statusState             // 同上(别名避撞字段名 status)
	setEffort  func(level string)       // /effort 热切(#33):改 agent opts + 底栏 + 快照
	effort     *string                  // 当前档位(setEffort nil 时直写)
	setModel   func(target string)      // /model 热切(#33):provider 名或裸模型 id
	listModels func() ([]string, error) // /model 无参候选:当前后端的模型清单(#33)
	doCompact  func()                   // /compact 手动压缩(#33)
	clearQueue func()                   // #44C:/new 清空忙时消息队列
	setTitle   func()                   // #46:/new、/resume 后刷新终端标题
	tasks      *tools.BackgroundJobs    // #48:后台任务表(/tasks 面板、退出确认)
	undo       func() string            // #51:撤销一问,返回提示文案
	redo       func() string            // #51:重做一问
	doContinue func() string            // #52:续最近会话
	doFork     func() string            // #52:分叉当前历史
	doInit     func() string            // #54:扫描项目生成 AGENTS.md 模板
	pendingPrompt string                // #55:项目命令展开后的提示词,由 repl 送进正常对话流
	mcp           *mcp.Manager          // #57:MCP server 面板/预热/停止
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
				fmt.Fprintf(st.out, "未知主题 %s。/theme 查看可用清单。\n", name)
				return true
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
