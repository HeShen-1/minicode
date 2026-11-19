// minicode 入口:cobra REPL + eval 子命令。
// Ctrl-C 语义照 Python 版:等输入时按下 = 退出;agent 干活时按下 = 中断本轮,历史保留。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/eval"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/mdrender"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/task"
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
			themeFlag, _ := cmd.Flags().GetString("theme")
			return repl(mode, resumeID, themeFlag)
		},
	}
	root.Flags().String("mode", "default", "权限档位: default|work|plan|yolo")
	root.Flags().StringP("resume", "r", "", "恢复历史会话(id 见 minicode sessions,可用唯一前缀)")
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
// 主题着色,写经 lipgloss.Writer——非 TTY 自动剥色,与状态行同一条降级路。
// 热切主题(/theme)后无需通知:每次渲染都读 statusTheme 当下值。
// w 是测试缝:生产零值走 lipgloss.Writer,测试换成可观察 buffer。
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
	fmt.Fprintln(c.out(), statusTheme.RenderToolLine(name, input, preview, isErr, duration))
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
// sessionPickerRows /resume 子框候选行(#33):时间 + 摘要一行。
func sessionPickerRows() []string {
	rows, _ := sessions.List(sessions.Dir(), config.BaseDir())
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		ts := r.StartedAt.Format("01-02 15:04")
		if r.StartedAt.IsZero() {
			ts = "-----"
		}
		out = append(out, ts+"  "+displaySummary(r.Summary))
	}
	return out
}

// sessionPickerIDs 与候选行同序的会话 ID(PickerPick 的返回值)。
func sessionPickerIDs() []string {
	rows, _ := sessions.List(sessions.Dir(), config.BaseDir())
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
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
		fmt.Fprintf(out, "%s  %s  %s\n", ts, r.ID, displaySummary(r.Summary))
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
func toolsetList(base string, gate *permission.Gate, reads *tools.ReadTracker) []tools.Tool {
	return []tools.Tool{
		tools.NewReadFileTracked(base, gate, reads),
		tools.NewWriteFile(base, gate),
		tools.NewEditFile(base, gate, reads),
		tools.NewRunCommand(base, gate),
		tools.NewGlob(base, gate), // 检索两件套(#21):只读档自动放行
		tools.NewGrep(base, gate),
	}
}

// newToolRegistry 主会话 registry(toolsetList 的注册表形态,兼容既有调用方)。
func newToolRegistry(base string, gate *permission.Gate, reads *tools.ReadTracker) *tools.Registry {
	return tools.NewRegistry(toolsetList(base, gate, reads)...)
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
	return "\n" + statusTheme.RenderPrompt() + src.Current()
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
	info       *theme.BannerInfo        // 状态页数据源(#33)
	statusSt   *statusState             // 同上(别名避撞字段名 status)
	setEffort  func(level string)       // /effort 热切(#33):改 agent opts + 底栏 + 快照
	effort     *string                  // 当前档位(setEffort nil 时直写)
	setModel   func(target string)      // /model 热切(#33):provider 名或裸模型 id
	listModels func() ([]string, error) // /model 无参候选:当前后端的模型清单(#33)
	doCompact  func()                   // /compact 手动压缩(#33)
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
		return true
	case "/sessions":
		// 子框选择(#33):选中即续聊,同 /resume 语义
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
			initial := 0
			if q == "/usage" {
				initial = 1
			}
			runViewer(os.Stdout, st.src, tabs, initial)
			return true
		}
		if err := runStats(st.out, 30); err != nil { // 非 TTY:文本报表
			fmt.Fprintf(st.out, "统计读取失败: %v\n", err)
		}
		return true
	case "/resume":
		// 子框选择(#33):只挂 box 即开——提交路径已收框,loop-top 的
		// DrawPromptBox 会带着子框重新画;Esc 取消,Enter 取 ID。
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
			printStatus(*st.status)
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
	// 行源(#24):TTY 进 cbreak——Shift+Tab 换档、bracketed paste 多行输入、
	// 自己回显才有这些键;非 TTY(管道/评测/测试)退回逐行 Scanner,
	// 非交互路径零 TTY 假设。退出前必须还原终端:cbreak 不还原,
	// 等于把无回显的终端留给用户 shell。
	src := newLineSource(os.Stdin, os.Stdout)
	defer src.Restore()
	// 边框输入框(#31):真终端 + 主题带框才装配;管道/评测/测试路径
	// box 恒为 nil,回显逐字节保持历史行为。
	if ttyDefaultTheme && src.IsTTY() { // TTY 默认 spectrum(#33 反馈:要丰富的颜色);管道/评测仍 plain
		if t, ok := themes["spectrum"]; ok {
			cur = t
			SetStatusTheme(t)
		}
	}
	var bx *inputBox
	if src.IsTTY() && (statusTheme.InputFrame == "round" || statusTheme.InputFrame == "double") {
		bx = newInputBox(os.Stdout, src.Width)
		bx.vis = src.Height() // 菜单/子框窗口行数预算(#33):全屏给全高
		src.EnableBox(bx)
	}
	// 固定布局(用户选 C):够高就切 alt-screen,header 钉顶、输出滚中间、
	// 输入框钉底。矮屏/非 TTY 保留上面的 line-mode 路径。
	var alt *altLayout
	var trans *transcript
	if bx != nil && usableAlt(src.Height()) {
		alt = &altLayout{height: src.Height(), width: src.Width()}
		trans = newTranscript(os.Stdout, alt.regionTop(), alt.regionBottom())
		bx.alt, bx.trans = alt, trans
		bx.vis = altFooterRows - 2 // 菜单/子框预算压到底部保留区内
		altMode = true
		fmt.Fprint(bx.out, alt.enter()+alt.setup()+at(alt.regionTop(), 1))
		fmt.Fprint(lipgloss.Writer, at(1, 1)+"\x1b[2K"+alt.headerText(sel.Model, displayCwd(base))+"\n")
		defer fmt.Fprint(bx.out, alt.exit())
	}
	// 固定布局下所有 transcript 输出走 counting writer,保证下一段落在 header
	// 下方而不是滚动区底;line-mode 仍直接写 os.Stdout,字节不变。
	ttyOut := io.Writer(os.Stdout)
	if trans != nil {
		ttyOut = trans.writer()
	}
	statusTTY = src.IsTTY()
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
	// toolset 工厂(#22):主 registry 与 task 子代理共用同一工厂——工具进工厂,
	// 主会话与子代理两端同享(子代理侧 task 已剔除,禁止嵌套 spawn)。
	toolset := func(gate *permission.Gate) []tools.Tool {
		return toolsetList(base, gate, reads)
	}
	// 会话事件流(#16):首问落盘,一会话一 JSONL,append-only。
	// 每个事件都 fsync,进程崩溃不丢已写入历史;落盘失败只停用记录,不影响会话。
	// 提前建 recorder:task 子代理的血缘(parent_session_id)取自父会话文件。
	rec := sessions.New(sessions.Dir())
	defer rec.Close()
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
	parentTools := append(toolset(gate), task.NewTool(task.Deps{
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
		Out:              os.Stdout,
	}))
	reg := tools.NewRegistry(parentTools...)
	meta := sessions.CollectMeta()
	metaPtr := &meta       // /model 热切同步已开会话元信息(#33 评审 #3)
	meta.Model = sel.Model // #15 之后实际用的模型来自 provider 配置,元信息必须同源
	// 固定布局的进度行走 counting writer;line-mode 保持 w=nil → 原 lipgloss.Writer
	// 剥色路径,管道/评测逐字节不变。
	var chromeOut io.Writer
	if trans != nil {
		chromeOut = trans.writer()
	}
	chrome := &replChrome{w: chromeOut} // 指针:每轮注入当前 busySpinner,读循环共享
	// v3 实时工具行:只有 alt-screen 且非 plain 主题才落运行行;其余路径
	// 仍由 ToolCalled 在完成后打印历史行。
	toolView := newToolView(trans, src.Width, base)
	chrome.tool = toolView
	flow := &turnFlow{}
	chrome.flow = flow
	src.SetToolToggle(toolView.Toggle)
	ag := &agent.Agent{
		Model:  model,
		System: config.SystemPromptFor(config.Profile(), mode),
		Tools:  reg,
		Out:    os.Stdout,
		Events: rec,                   // agent loop 的 turn/message 事件走同一记录器
		Opts:   config.GenerateOpts(), // #18 + #33:[effort] 键/env 兜底;nil = thinking 关
		Chrome: chrome,                // 进度行按主题着色(热切即时生效)
	}
	agRef = ag // task 子代理懒取当前主模型(#33 评审 #2)
	// 启动横幅 = 主题的第一屏(plain 的 "line" 形态:管道与历史 printf 逐字节
	// 一致,真终端换成吉祥物形态 #31;其余主题 quiet/boot/wordmark)。
	// TTY 横幅用短形目录防整行折行(2026-11-18 实机截图:满路径把第三行顶爆)。
	// 经 lipgloss.Writer:非 TTY 自动剥色。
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
	if trans != nil {
		trans.writeLines(statusTheme.BannerLines(bannerInfo))
	} else {
		statusTheme.WriteBanner(lipgloss.Writer, bannerInfo)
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
	uiCfg, uierr := config.LoadUI()
	if uierr != nil {
		return fmt.Errorf("ui 配置: %w", uierr)
	}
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
	messages := []llm.Message{} // 跨轮历史:模型唯一的记忆
	quit := false
	if resumeID != "" {
		// --resume(#19):只重建对话,不重跑工具副作用(与 /resume 同一条语义)。
		if err := resumeInto(os.Stdout, &messages, reads, base, resumeID); err != nil {
			return err
		}
	}

	curSel := sel // 当前 selection:裸 id 回退落这里,不落启动值(评审 #1)
	// 内置斜杠命令(#25):指针直通 repl 的活局部量,/new 在提问入口就地复位。
	cmdOut := io.Writer(os.Stdout) // 斜杠命令输出统一出口(#33)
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
			refreshBoxStatus()
		},
		listModels: func() ([]string, error) { // /model 无参候选(#33 反馈轮 11)
			return llm.FetchModelIDs(curSel.Protocol, curSel.BaseURL, curSel.APIKeyEnv)
		},
		doCompact: func() { // /compact(#33):模型摘要替换旧历史
			history.CompactNow(context.Background(), ag.Model, &messages, cmdOut, rec)
		},
		effort:   &status.Effort,
		src:      src,
		info:     &bannerInfo,
		statusSt: &status,
		banner: func() { // TTY 清屏重印新主题横幅(#33 反馈:顶部标识跟着换)
			if src.IsTTY() {
				if alt != nil { // 固定布局:只清滚动区,header 与滚动区设置重建
					fmt.Fprint(bx.out, alt.setup()+at(alt.regionTop(), 1))
					fmt.Fprint(lipgloss.Writer, at(1, 1)+"\x1b[2K"+alt.headerText(bannerInfo.Model, bannerInfo.DirShort)+"\n")
					trans.reset()
				} else {
					fmt.Print("\x1b[2J\x1b[H")
				}
				if trans != nil {
					trans.writeLines(statusTheme.BannerLines(bannerInfo))
				} else {
					statusTheme.WriteBanner(lipgloss.Writer, bannerInfo)
				}
			}
		},
	}
	for {
		// 回到等输入态只从这一个出口重绘(Review #12/#13)。框形态(#31)
		// 走 DrawPromptBox(自带主题快照与光标控制,直写终端);
		// 行形态经 lipgloss.Writer:主题化提示词在非 TTY 自动剥色,
		// plain 本就无色、逐字节不变。
		if src.UseBox() {
			// Fresh placement \n handled inside DrawPrompt (only when box not on screen):
			// 新落位的换行收进 DrawPrompt(仅框不在屏时);shift+tab 回环是纯重画,
			// 在这里补换行会每按一次把整框下推一行、顶边框叠一层(实机截图 9)
			src.DrawPromptBox()
		} else {
			fmt.Fprint(lipgloss.Writer, replPrompt(src))
		}
		var line string
		select {
		case l, ok := <-lines:
			if !ok {
				fmt.Fprintln(lipgloss.Writer, "\n"+statusTheme.RenderExit())
				return nil
			}
			line = l
		case <-modeKeys: // Shift+Tab(#24):default → work → plan → yolo 循环,即时生效
			status.Mode = permission.NextMode(gate.Mode())
			gate.SetMode(status.Mode)
			refreshBoxStatus()
			continue
		case cmd := <-picks: // 子框选中(#33 /resume、/theme):取到的已是完整命令
			if cmd != "" {
				runSlash(cmd, slash)
				if quit {
					return nil
				}
			}
			continue
		case <-sig:
			src.ClearBox() // 等待输入时 Ctrl-C:框退场不留残影
			fmt.Println("\n(已中断退出)")
			return nil
		}
		q := strings.TrimSpace(line)
		if q == "" {
			continue
		}
		if q == "exit" || q == "quit" {
			return nil
		}
		if strings.HasPrefix(q, "/") { // 内置命令(#25):斜杠一律本地消化,绝不发给模型
			runSlash(q, slash)
			if quit {
				return nil
			}
			continue
		}
		rec.Open(meta, q) // 首问定文件名并写 session_meta;后续调用是 no-op
		userMsg := llm.Message{
			Role:   "user",
			Blocks: []llm.Block{{Type: llm.BlockText, Text: q}},
		}
		messages = append(messages, userMsg)
		rec.Message(userMsg) // IR 消息原样内嵌进事件行

		// 对话边界压缩:动手前先瘦身(切点安全,见 history.MaybeCompact)
		history.MaybeCompact(context.Background(), ag.Model, &messages, os.Stdout, rec) // /model 热切跟随(评审 #2)

		// 每轮动手前按当前档位重建 system prompt(#24):Shift+Tab 换档对模型
		// 同样即时生效。只在 Run 间隙的主 goroutine 写,不与 agent goroutine 竞态。
		ag.System = config.SystemPromptFor(config.Profile(), gate.Mode())
		// 回答另起一行(#25);提示词先落,正文/进度随后流入(打字机)。
		// 同样经 lipgloss.Writer:非 TTY 剥色。
		switch {
		case src.UseBox():
			// 收框序列已自带行分隔(Collapse 光标落在回显下一行)
		case src.IsTTY():
			fmt.Fprint(lipgloss.Writer, "\n") // TTY 无框(paperwhite):补行分隔,无前缀
		default:
			fmt.Fprint(lipgloss.Writer, answerPrefix(line)) // 管道:历史口径
		}
		runCtx, cancel := context.WithCancel(context.Background())
		busy := newBusySpinner(os.Stdout, src.IsTTY())
		chrome.busy = busy
		flow.toolSinceText = false // 新一问:上一问的工具批次已经结束
		printer := &streamPrinter{
			w: ttyOut, tty: src.IsTTY(), th: statusTheme, busy: busy,
			rich: toolView.enabled(), flow: flow,
		}
		busy.Start()               // 提交即给反馈,别让 GLM 的首次沉默像卡死
		src.ResetPermissionAbort() // 新一轮解封权限问询(上轮 Esc 取消过也恢复)
		src.SetRunning(true)       // 此刻起 Esc = 打断本回合
		done := make(chan agent.RunResult, 1)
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
			}
		}
		src.SetRunning(false) // 本轮收口:Esc 回到普通编辑语义
		cancel()              // 本轮显式收口,幂等(Review #14:defer 在 for 里一轮堆一个,直到 repl 退出才释放)
		busy.Stop()           // 一轮没出任何内容也别留转轮
		printer.Flush()       // 冲出最后一段(中断/失败也冲,已渲染的部分不留半截)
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
			trans.gap()
			fmt.Fprintln(ttyOut, statusTheme.RenderTurnLine(res.Turns, config.MaxTurns, res.TokensIn, res.TokensOut))
		}
		// 状态行折账(#25):token 会话累计;turn 取当前/上一问的 loop 轮次,
		// 与回合日志 [turn n/20] 同一个数字、同一语义(口径唯一,不再是两套数字)。
		foldRun(&status, res)
		refreshBoxStatus()
		printStatus(status)
	}
}
