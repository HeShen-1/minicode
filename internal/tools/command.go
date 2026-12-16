package tools

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
)

// CommandHooks 是 run_command 的显示层回调(#48)。tools 包不认识 TUI,只认这五个口子。
// nil = 非流式路径(评测/测试逐字节不变)。jobID 每次调用唯一,显示层据此把回调
// 绑定到正确的 transcript 块——后台任务完成时该块早已不是「当前工具」。
type CommandHooks interface {
	Started(jobID int, command string)           // 命令启动(在 cmd.Start 前,块绑定此时有效)
	Chunk(jobID int, line string)                // 一行输出到达
	TimeoutSoon(jobID int, remain time.Duration) // 即将转后台的提示
	Backgrounded(jobID, bgID int)                // 超时转后台,停掉实时刷新
	Finished(jobID, bgID, exitCode int)          // 后台任务完成(BEL + 块收口)
}

// CommandStream 区分 stdout/stderr,让显示层独立处理未结束的行(#102)。
type CommandStream uint8

const (
	CommandStdout CommandStream = iota
	CommandStderr
)

// CommandByteHooks 是 CommandHooks 的可选显示扩展(#102)。Started 后询问绑定,
// 未准入或未绑定的任务返回 nil。回调同步消费借用的只读切片,不得保留它。
// stdout/stderr 可以并发回调,只做有界采集,避免在采集锁内重入工具或写屏。
type CommandByteHooks interface {
	BindCommandBytes(jobID int) func(stream CommandStream, p []byte)
}

// CommandProcessHooks 区分授权后准备启动、真正运行和前台退出(#103)。
type CommandProcessHooks interface {
	ProcessStarted(jobID int)
	ForegroundEnded(jobID int)
}

// CommandRunner 持有 run_command 的跨调用状态(#48):超时、后台任务表、显示回调。
// 它是工厂——gate 由 NewTool 时传入,父/子代理各用各的档位。
type CommandRunner struct {
	timeout   time.Duration
	bg        *BackgroundJobs
	hooks     CommandHooks
	extraIact map[string]string // 用户追加的交互命令(评审 #17:黑名单不再硬编码)
	nextID    int
	mu        sync.Mutex
}

// CommandOption 配置 CommandRunner 的可选口子(#48)。
type CommandOption func(*CommandRunner)

// WithCommandTimeout 设置命令超时(#48)。
func WithCommandTimeout(d time.Duration) CommandOption {
	return func(r *CommandRunner) { r.timeout = d }
}

// WithCommandHooks 注入显示层回调(#48);nil = 不流式。
func WithCommandHooks(h CommandHooks) CommandOption {
	return func(r *CommandRunner) { r.hooks = h }
}

// WithInteractiveExtra 追加交互命令黑名单(评审 #17:可配置口)。
// 追加语义:内置表是不可移除的安全底线,用户只能往上加项目专属命令。
func WithInteractiveExtra(names []string) CommandOption {
	return func(r *CommandRunner) {
		if r.extraIact == nil {
			r.extraIact = make(map[string]string, len(names))
		}
		for _, n := range names {
			r.extraIact[filepath.Base(strings.TrimSpace(n))] = "用户配置的交互命令"
		}
	}
}

// NewCommandRunner 造一个 runner:默认 60s 超时(与历史硬编码同口径)。
func NewCommandRunner(opts ...CommandOption) *CommandRunner {
	r := &CommandRunner{timeout: 60 * time.Second, bg: NewBackgroundJobs()}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Background 返回后台任务表,供 /tasks 面板与退出确认消费(#48)。
func (r *CommandRunner) Background() *BackgroundJobs { return r.bg }

func (r *CommandRunner) nextJobID() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	return r.nextID
}

// NewRunCommand 兼容旧签名(评测/单测):默认超时、无显示回调、独立后台表。
func NewRunCommand(base string, gate *permission.Gate) Tool {
	return NewCommandRunner().NewTool(base, gate)
}

// NewTool 造一条绑定 gate 的 run_command 工具(#48)。
func (r *CommandRunner) NewTool(base string, gate *permission.Gate) Tool {
	base, _ = filepath.Abs(base)
	return Tool{
		gate:        gate,
		Name:        "run_command",
		Description: "在工作目录内执行一条 shell 命令。",
		Action:      permission.ActionExecute,
		Properties: map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "要执行的命令",
			},
		},
		Required: []string{"command"},
		Run: func(ctx context.Context, input map[string]any) (string, bool) {
			return r.run(ctx, base, gate, input)
		},
	}
}

// NewOutputTool 造 task_output 工具:读后台任务的完整输出与状态。
// 动机:此前命令超时转后台后模型只拿到一句「已转后台」,再没有任何办法读到
// 结果——长命令(go test ./...、make eval)的输出等于丢了。只读、不走权限门
// (命令本身已经过审批,这里只是把它已经产生的输出读回来)。
func (r *CommandRunner) NewOutputTool() Tool {
	return Tool{
		Name:        "task_output",
		Description: "读取后台任务(#id)的完整输出与状态。命令超时转后台后,用 /tasks 或 list_background_tasks 查 ID,再用本工具取结果。",
		Action:      permission.ActionRead,
		Properties: map[string]any{
			"id": map[string]any{
				"type":        "integer",
				"description": "后台任务 ID(转后台提示里的 #N)",
			},
		},
		Required: []string{"id"},
		Run: func(ctx context.Context, input map[string]any) (string, bool) {
			id, _ := input["id"].(int)
			if f, ok := input["id"].(float64); ok {
				id = int(f)
			}
			out, ok := r.bg.output(ctx, id)
			if !ok {
				return fmt.Sprintf("错误: 没有后台任务 #%d(用 list_background_tasks 查看现有任务)", id), true
			}
			return out, false
		},
	}
}

// NewListTool 造 list_background_tasks 工具:列出后台任务 ID/状态/尾部输出,
// 与 /tasks 面板同源。
func (r *CommandRunner) NewListTool() Tool {
	return Tool{
		Name:        "list_background_tasks",
		Description: "列出超时转后台的命令任务(ID、运行中/已完成、退出码、输出尾部)。配合 task_output 读取完整输出。",
		Action:      permission.ActionRead,
		Run: func(_ context.Context, _ map[string]any) (string, bool) {
			jobs := r.bg.List()
			if len(jobs) == 0 {
				return "没有后台任务。", false
			}
			var sb strings.Builder
			for _, j := range jobs {
				state := "运行中"
				if j.Done {
					state = fmt.Sprintf("已完成 exit %d", j.ExitCode)
				}
				fmt.Fprintf(&sb, "#%d [%s] %s\n", j.ID, state, j.Command)
				for _, l := range j.Tail {
					fmt.Fprintf(&sb, "    %s\n", l)
				}
			}
			return sb.String(), false
		},
	}
}

func (r *CommandRunner) run(ctx context.Context, base string, gate *permission.Gate, input map[string]any) (string, bool) {
	command, _ := input["command"].(string)
	if command == "" {
		return "错误: 缺少 command 参数", true
	}
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: command}
	d, reason, answer := gate.CheckV2(ctx, req)
	if err := ctx.Err(); err != nil {
		return canceled(err), true
	}
	if d != permission.Allow {
		if answer.Decision == permission.OutcomeDeny {
			return "用户拒绝执行该命令。", false
		}
		return fmt.Sprintf("错误: 权限拒绝: %s(如需执行,请让用户调整 --mode 档位或 .minicode.toml [permissions] 规则)", reason), true
	}
	if why := r.interactiveCommand(command); why != "" {
		return fmt.Sprintf("错误: 命令 %q 需要交互式终端(TTY:%s),minicode 不分配 PTY,请改用非交互方式。", command, why), true
	}

	jobID := r.nextJobID()
	if r.hooks != nil {
		r.hooks.Started(jobID, command) // 必须在 cmd.Start 前:此后输出 goroutine 就可能回调
	}

	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = base
	cmd.Env = MinimalEnv()
	configureProcessGroup(cmd)
	hardenProcess(cmd) // Linux:Pdeathsig 防 minicode 崩溃留孤儿(#48)
	var observe func(CommandStream, []byte)
	if h, ok := r.hooks.(CommandByteHooks); ok {
		observe = h.BindCommandBytes(jobID)
	}
	stdout := &streamCollector{hooks: r.hooks, jobID: jobID, observe: observe, stream: CommandStdout}
	stderr := &streamCollector{hooks: r.hooks, jobID: jobID, observe: observe, stream: CommandStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	processHooks, _ := r.hooks.(CommandProcessHooks)
	foreground := true
	if processHooks != nil {
		defer func() {
			if foreground {
				processHooks.ForegroundEnded(jobID)
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return canceled(err), true
	}
	if err := cmd.Start(); err != nil {
		return fmt.Sprintf("错误: 命令无法启动: %v", err), true
	}

	if processHooks != nil {
		processHooks.ProcessStarted(jobID)
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		// Wait 已等两条拷贝 goroutine 收口;后台任务表无需继续持有展示绑定(#102)。
		stdout.observe, stderr.observe = nil, nil
		done <- err
	}()

	// 超时前 5s 提示;5s 超时的命令没有提示窗口,直接不挂这个定时器。
	var soonC <-chan time.Time
	if r.timeout > 5*time.Second {
		t := time.NewTimer(r.timeout - 5*time.Second)
		defer t.Stop()
		soonC = t.C
	}
	to := time.NewTimer(r.timeout)
	defer to.Stop()
	started := time.Now()

	for {
		select {
		case err := <-done:
			return commandResult(ctx, cmd, err, stdout, stderr)
		case <-soonC:
			if r.hooks != nil {
				r.hooks.TimeoutSoon(jobID, 5*time.Second)
			}
		case <-to.C:
			if ctx.Err() != nil {
				_ = killProcessGroup(cmd.Process)
				<-done
				return canceled(ctx.Err()), true
			}
			// 超时转后台:进程照跑,工具立即返回,agent 继续干别的(#48)。
			foreground = false
			bg := r.bg.add(command, jobID, cmd.Process, stdout, stderr, started)
			if r.hooks != nil {
				r.hooks.Backgrounded(jobID, bg.ID)
			}
			go r.follow(bg, done, cmd)
			return fmt.Sprintf("已转后台任务 #%d(命令仍在运行,稍后用 task_output id=%d 读取结果;状态见 list_background_tasks)", bg.ID, bg.ID), false
		case <-ctx.Done():
			// 用户 Esc/Ctrl-C 打断:仍杀进程(现语义保留,#48)。
			_ = killProcessGroup(cmd.Process)
			<-done
			return "(命令已被用户中断)", true
		}
	}
}

// follow 等待已转后台的进程退出,记账并通知显示层(#48)。
func (r *CommandRunner) follow(bg *bgJob, done <-chan error, cmd *exec.Cmd) {
	err := <-done
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	r.bg.finish(bg.ID, code, err)
	if r.hooks != nil {
		r.hooks.Finished(bg.jobID, bg.ID, code)
	}
}

// commandResult 组装回传模型的工具结果:截断口径与 #48 之前逐字节一致。
func commandResult(ctx context.Context, cmd *exec.Cmd, err error, stdout, stderr *streamCollector) (string, bool) {
	if err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			return fmt.Sprintf("错误: 命令无法启动: %v", err), true
		}
	}
	out := stdout.text()
	if s := stderr.text(); s != "" {
		out += "\n[stderr]\n" + s
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	return Truncate(ctx, fmt.Sprintf("[exit %d]\n%s", code, strings.TrimRight(out, "\n"))), false
}

// streamCollector 把输出按行切开回调显示层,同时保留完整文本供模型结果使用。
// stdout/stderr 各一个;os/exec 对非 *os.File writer 各起一条拷贝 goroutine,故加锁。
type streamCollector struct {
	mu      sync.Mutex
	full    bytes.Buffer
	pending []byte
	hooks   CommandHooks
	jobID   int
	observe func(CommandStream, []byte)
	stream  CommandStream
}

func (c *streamCollector) Write(p []byte) (int, error) {
	n := len(p)
	c.mu.Lock()
	if c.observe != nil {
		c.observe(c.stream, p)
	}
	c.pending = append(c.pending, p...)
	for {
		i := bytes.IndexByte(c.pending, '\n')
		if i < 0 {
			break
		}
		line := string(c.pending[:i])
		c.pending = c.pending[i+1:]
		c.full.WriteString(line)
		c.full.WriteByte('\n')
		if c.hooks != nil {
			c.hooks.Chunk(c.jobID, line)
		}
	}
	c.mu.Unlock()
	return n, nil
}

func (c *streamCollector) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pending) > 0 {
		c.full.Write(c.pending) // 末尾无换行的残留也算输出
		c.pending = nil
	}
	return c.full.String()
}

// tail 返回最近 n 行(输出尾部预览,#48 的 /tasks 面板用)。
func (c *streamCollector) tail(n int) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines := strings.Split(strings.TrimRight(c.full.String(), "\n"), "\n")
	if len(lines) == 0 || (len(lines) == 1 && lines[0] == "") {
		return nil
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// interactiveCommands 需要 TTY 才能工作的命令(#48):minicode 不分配 PTY,
// 直接拒绝并说明,避免命令挂死等超时。键是命令名(filepath.Base 后)。
// 评审 #17:这是安全底线(不可配置移除);项目专属命令经
// [agent].interactive_extra_commands 追加(WithInteractiveExtra)。
var interactiveCommands = map[string]string{
	"top": "全屏进程监视器", "htop": "全屏进程监视器", "btop": "全屏进程监视器",
	"vim": "全屏编辑器", "vi": "全屏编辑器", "nvim": "全屏编辑器", "nano": "全屏编辑器", "emacs": "全屏编辑器",
	"less": "翻页器", "more": "翻页器", "man": "手册翻页器",
	"watch": "全屏周期刷新", "ssh": "远程交互会话", "tmux": "终端复用器", "screen": "终端复用器",
}

// interactiveShellNames 会把后续字符串当命令跑的 shell(#48):解开一层再查。
var interactiveShellNames = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true}

// interactiveCommand 识别需要 TTY 的命令(#48);拒绝时返回原因,否则空串。
// 评审修复:此前「只查首个非赋值 token」漏掉 sudo vim、cd x && vim、
// bash -c top 一类——按 ;/&&/||/| 分段逐段查,剥 sudo/env/nice/nohup 前缀,
// 解开一层 sh -c "…"。仍是启发式(不做完整 shell 解析),但常见逃逸都堵上。
func (r *CommandRunner) interactiveCommand(command string) string {
	for _, seg := range strings.FieldsFunc(command, func(c rune) bool {
		return c == ';' || c == '&' || c == '|'
	}) {
		if why := r.interactiveSegment(seg, 0); why != "" {
			return why
		}
	}
	return ""
}

func (r *CommandRunner) interactiveSegment(seg string, depth int) string {
	fields := strings.Fields(strings.TrimSpace(seg))
	for len(fields) > 0 { // VAR=x 与 sudo/env/nice/nohup 都不是命令本体
		b := filepath.Base(fields[0])
		if strings.Contains(fields[0], "=") {
			fields = fields[1:]
			continue
		}
		if b == "sudo" || b == "env" || b == "nice" || b == "nohup" {
			fields = fields[1:]
			continue
		}
		break
	}
	if len(fields) == 0 {
		return ""
	}
	name := filepath.Base(fields[0])
	if why, ok := interactiveCommands[name]; ok {
		return why
	}
	if why, ok := r.extraIact[name]; ok {
		return why
	}
	if interactiveShellNames[name] && depth < 2 {
		for i := 1; i < len(fields); i++ {
			if fields[i] == "-c" && i+1 < len(fields) {
				return r.interactiveSegment(strings.Trim(fields[i+1], `"'`), depth+1)
			}
		}
	}
	if name == "tail" {
		for _, f := range fields[1:] {
			if f == "-f" || f == "-F" || strings.HasPrefix(f, "-") && strings.Contains(f, "f") {
				return "持续跟随输出"
			}
		}
	}
	return ""
}

// MinimalEnv 不把宿主凭据继承给模型发起的命令或 MCP。
func MinimalEnv() []string {
	env := []string{}
	for _, entry := range os.Environ() {
		k, _, _ := strings.Cut(entry, "=")
		switch k {
		case "PATH", "HOME", "USER", "LANG", "TMPDIR", "TERM":
			env = append(env, entry)
		default:
			if strings.HasPrefix(k, "LC_") {
				env = append(env, entry)
			}
		}
	}
	return env
}
