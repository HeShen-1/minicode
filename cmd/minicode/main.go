// minicode 入口:cobra REPL + eval 子命令。
// Ctrl-C 语义照 Python 版:等输入时按下 = 退出;agent 干活时按下 = 中断本轮,历史保留。
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/eval"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/mdrender"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/todos"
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
		Short: "跑 25 任务评测集(改完 prompt/代码后回归)",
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

// Retrying 模型调用重试(#63):收起转轮,落一行暗级耳语,再把转轮起回来——
// 等待期间界面既有「Ns 后重试 i/N」的说明,也还有活动感。plain 与管道经
// colorprofile 自动降级成纯文本。
func (c replChrome) Retrying(n llm.RetryNotice) {
	if c.busy != nil {
		c.busy.Stop()
	}
	fmt.Fprintln(c.out(), statusTheme.RenderWhisper("✦ "+n.String()))
	if c.busy != nil {
		c.busy.Start()
	}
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
			case llm.BlockImage:
				// #64:图片不进 markdown 正文(base64 会把文件撑爆),只记一行来源
				fmt.Fprintf(&sb, "## 附件图片\n\n%s\n\n", b.Text)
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
		cmd.NewListTool(),         // 后台任务表(配合 run_command 超时转后台)
		cmd.NewOutputTool(),       // 读后台任务完整输出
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

// adoptSession 接管历史会话文件续写并恢复 todo 面板状态(#47/#53 A):
// --resume 与 /continue 的同构收口(原先两处各写一份)。Adopt 失败也照样
// 恢复 todo——历史已重建进内存,面板该跟着内存走(拆分时对齐的原 /continue
// 提前返回路径;失败文案仍由调用方给出)。返回是否装载了 todo,调用方据此
// 决定要不要重画 header。
func adoptSession(rec *sessions.Recorder, todoStore *todos.Store, base, id string) (adoptErr error, todoLoaded bool) {
	path, err := sessions.ResolvePath(sessions.Dir(), base, id)
	if err != nil {
		return nil, false // 解析不到会话文件:不接管(调用方落新文件),todo 也不恢复
	}
	adoptErr = rec.Adopt(path)
	if f, err := os.Open(path); err == nil {
		if items, e := sessions.TodoState(f); e == nil {
			todoStore.Load(items)
			todoLoaded = true
		}
		f.Close()
	}
	return adoptErr, todoLoaded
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
