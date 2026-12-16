// minicode 入口:cobra REPL + eval 子命令。
// Ctrl-C 语义照 Python 版:等输入时按下 = 退出;agent 干活时按下 = 中断本轮,历史保留。
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/eval"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/todos"
	"github.com/HeShen-1/minicode/internal/tools"
)

func main() {
	if err := newRoot().Execute(); err != nil {
		os.Exit(cliExitCode(err))
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "minicode",
		Short: "个人 CLI code agent(单用户,GLM 中转)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("print") {
				return runPrint(cmd, args)
			}
			legacy, _ := cmd.Flags().GetBool("legacy-ui")
			if !legacy && !cmd.Flags().Changed("theme") && term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) {
				return runNewUI(cmd)
			}
			for _, flag := range []string{"no-session", "model", "max-turns", "timeout", "lang"} {
				if !cmd.Flags().Changed(flag) {
					continue
				}
				cmd.SilenceUsage = true
				switch flag {
				case "timeout":
					return usageError("--timeout requires --print")
				case "lang":
					return usageError("--lang requires the default interactive TUI")
				default:
					return usageError("--%s requires --print or the default interactive TUI", flag)
				}
			}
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
	root.Flags().String("theme", "", "交互主题: eclipse|plain|自定义名(覆盖 .minicode.toml 的 theme 键)")
	root.Flags().String("lang", "", "Interactive UI language: en|zh (default: configured language or en)")
	root.Flags().Bool("legacy-ui", false, "Use the legacy interactive UI (temporary compatibility flag)")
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
	addPrintFlags(root)
	root.AddCommand(newInspectCommand())
	root.AddCommand(newUIProtoCmd())
	return root
}

// replChrome 是 agent 进度行的主题渲染器(主题系统):工具/回合行按当前
// 主题着色。w 是动态出口(经 Screen 的 colorprofile 降级,固定布局下再套
// transcript 记账,#37/#38)。热切主题(/theme)后无需通知:每次渲染都读
// statusTheme 当下值。w 为 nil 是零值兜底(测试/历史路径),生产恒注入。
type replChrome struct {
	w     io.Writer
	busy  *busySpinner // 工具行落到前收掉转轮(可 nil)
	tool  *toolView    // alt-screen 实时工具行(v3);nil = 历史路径
	flow  *turnFlow    // 工具行 → 正文的分块状态(可 nil)
	flush func()       // #65:进度输出/工具行落屏前先冲出流式正文(repl 每轮注入,可 nil)
	clock *permClock   // #65:等用户授权的计时;nil = 不计(零值兜底/测试)
}

// permClock 记录工具卡在权限问询上的时长(#65):since 是当前问询挂起的起点,
// wait 是自上一次工具行以来的累计(纳秒)。replChrome 按值传递方法,所以挂在
// 指针上;子代理的问询从别的 goroutine 冒泡上来,用原子量。
type permClock struct {
	since, wait atomic.Int64
}

// flushText #65:工具行与进度行落屏前,先把流式正文里已到齐的段落冲出。
// 模型常在一段说明文字之后直接调工具(「我先读一下文件」+ tool_call);正文
// 按段落缓冲,不冲出的话这句话排在工具行后面才出现。
func (c replChrome) flushText() {
	if c.flush != nil {
		c.flush()
	}
}

// PermissionAsked / PermissionResolved 实现 permissionObserver(#65):权限问询
// 挂起/落槌时让当前工具行换状态。permissionObserver 接口定义在
// toolview_lifecycle.go。
func (c replChrome) PermissionAsked(req permission.Request) {
	if c.busy != nil {
		c.busy.Stop() // 问询挂起期间不让转轮转:line-mode 下它每帧清行,会把文本问句的「允许吗?」盖掉
	}
	if c.clock != nil {
		c.clock.since.Store(time.Now().UnixNano())
	}
	if c.tool != nil {
		c.tool.PermissionAsked(req)
	}
}

func (c replChrome) PermissionResolved(allow bool) {
	if c.clock != nil {
		if start := c.clock.since.Swap(0); start != 0 {
			c.clock.wait.Add(time.Now().UnixNano() - start)
		}
	}
	if c.tool != nil {
		c.tool.PermissionResolved(allow)
	}
}

// waitedForPermission 取走「自上一次工具行以来等用户授权」的时长。固定布局下
// 工具行自己已经扣过(toolView),这里只是清账;line-mode 只在完成时打一行,
// 由这里扣。
func (c replChrome) waitedForPermission() time.Duration {
	if c.clock == nil {
		return 0
	}
	return time.Duration(c.clock.wait.Swap(0))
}

// resumeBusy #65:工具批次收口后静默片刻再把转轮起回来。模型拿到工具结果到
// 下一段输出之间常有好几秒,这段时间界面不该像空闲;同一批次里相邻两次
// 工具调用只隔几毫秒,下一条工具行/正文一到就会取消它,不会闪。
func (c replChrome) resumeBusy() {
	if c.busy != nil {
		c.busy.Schedule(busyResumeDelay)
	}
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
	c.flushText()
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
	c.flushText()
	if c.busy != nil {
		c.busy.Stop()
	}
	if c.tool != nil && c.tool.Finish(name, input, preview, isErr, duration) {
		c.waitedForPermission() // 工具行已自行扣除等待,这里只清账
		if c.flow != nil {
			c.flow.toolSinceText = true
		}
		c.resumeBusy()
		return // 实时行已原地收口,不再补打一行
	}
	// 历史路径(plain / line-mode)只在交互 TTY 上对齐这几条口径;非 TTY(管道、
	// 评测,哪怕显式指定了个性主题)保持历史渲染,一个字节都不动。
	if !statusTTY {
		line := statusTheme.RenderToolLine(name, linkToolInput(input), linkifyPaths(preview), isErr, duration) // #46
		c.writeToolCompletion(name, line)
		c.resumeBusy()
		return
	}
	if waited := c.waitedForPermission(); waited > 0 && duration > waited { // #65:耗时不含等人授权
		duration -= waited
	}
	var line string
	switch {
	case isDenial(preview) && statusTheme.Name != "plain": // 未执行:不给「执行了多久」的耗时
		line = statusTheme.RenderToolDenied(name, linkToolInput(input), linkifyPaths(preview))
	default:
		if commandFailed(name, preview) {
			isErr = true // #65:非零退出码不是工具层错误,但工具行不能画成成功
		}
		line = statusTheme.RenderToolLine(name, linkToolInput(input), linkifyPaths(preview), isErr, duration) // #46
	}
	c.writeToolCompletion(name, line)
	c.resumeBusy()
}

func (c replChrome) writeToolCompletion(name, line string) {
	out := c.out()
	if !c.tool.bindLineModeCompletion(out, name, line) {
		fmt.Fprintln(out, line)
	}
}

// TurnStats 回合统计。富主题(alt-screen + 非 plain)不在每个模型轮次里插一行,
// 由 repl 在本问结束时统一落一条;plain/line-mode 保持历史逐轮输出。
func (c replChrome) TurnStats(turn, max, in, out int) {
	if c.tool != nil && c.tool.endExploration() {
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
