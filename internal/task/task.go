// Package task 实现 task 子代理工具(#22):主 agent 派杂活给全新上下文的子 agent,
// 同步阻塞到完成,报告作为 tool_result 回传主循环。
package task

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

// MaxConcurrent task 子代理并发上限:第 4 个并发调用阻塞等位。
const MaxConcurrent = 3

// ChildMaxTurns 子代理轮次上限:杂活不该比主任务跑得久。主循环缺省不限轮,
// 子代理保留上限——它同步阻塞主回合,失控没人看得见。到顶走收尾轮
// (agent/turnlimit.go):最后一轮停用工具,模型写总结。
const ChildMaxTurns = 15

// MaxReportRunes 报告字数上限:主循环要的是精华不是过程。
const MaxReportRunes = 500

// truncationNote 硬截断标记:主模型知道报告被剪过,别拿它当全文引用。
const truncationNote = "\n[报告超限截断]"

// ChildSystemPrompt 子代理的精简中文 system prompt:只保留干活必需的
// 身份、边界与报告格式。主历史不进子上下文——prompt 即全部背景。
func ChildSystemPrompt(base string) string {
	return "你是 minicode 的子代理,完成主代理派来的单一任务。" +
		"工作目录: " + base + "(读写只限此目录;Linux,Python 用 python3)。\n" +
		"规则:\n" +
		"- prompt 就是全部背景,直接干活,不要向用户提问;\n" +
		"- 被拒或报错就换思路,不原样重试;\n" +
		"- 完成后输出最终报告:自包含、不超过 500 字,按「结论 / 发现 / 建议动作」组织。\n" +
		"主代理只看得到你的最终报告,看不到过程——报告必须独立可读。"
}

// TruncateReport 硬截断兜底:模型不守 ≤500 字约束时,保留前 500 字加截断标记。
func TruncateReport(report string) string {
	if utf8.RuneCountInString(report) <= MaxReportRunes {
		return report
	}
	r := []rune(report)
	return string(r[:MaxReportRunes]) + truncationNote
}

// TruncatedReport 报告是否被截断(#49):进度块收口时如实标注。
func TruncatedReport(report string) bool {
	return utf8.RuneCountInString(report) > MaxReportRunes
}

// SessionID 从会话文件路径取 id(文件名 stem);空路径 → 空串。
// REPL 以 rec.Path() 传入父会话 id,子会话 meta 记血缘。
func SessionID(path string) string {
	if path == "" {
		return ""
	}
	return strings.TrimSuffix(filepath.Base(path), ".jsonl")
}

// AskForGateFunc 给一扇权限门的档位读取器,换一个「按这扇门说话」的问询端
// (Deps.AskForGate,#65)。子门停在 Deps.Mode(启动时的 --mode),不跟随主 REPL
// 的 Shift+Tab;主门被切走后两门档位不同,而落授权的是子门——模态的授权范围
// 标注与事后说明必须读子门,否则会对「a 是否写入配置」给出与落槌相反的承诺。
// 所以子门的问询端只能按门来要,没有「不分门、共用一个」的接法。
type AskForGateFunc func(mode func() permission.Mode) permission.AskFunc

// Deps 组装 task 工具所需的全部外部依赖。字段全导出:REPL 一次性装配。
type Deps struct {
	Base          string // 工作目录(子代理工具的圈死边界)
	Mode          permission.Mode
	Rules         permission.Rules
	AskForGate    AskForGateFunc       // 子门的问询端(#65,见 AskForGateFunc):子代理的 Ask 冒泡到 REPL;nil = 一律拒绝(fail-safe)
	Persist       func([]string) error // 命令 always-allow 持久化(与主会话同路)
	Toolset       ToolsetFunc          // 子代理工具工厂(镜像主工具集)
	MainModel     llm.LanguageModel    // 缺省子模型 = 主模型
	MainModelName string               // 主模型 id(session meta 用)
	// MainModelGet/MainModelNameGet 是懒取版(#33 /model 热切):给了就优先于
	// 上面两个静态值,子代理每次 spawn 都拿到当前主模型。
	MainModelGet     func() llm.LanguageModel
	MainModelNameGet func() string
	SessionsRoot     string        // 子会话 JSONL root;空 = 子会话不落盘
	ParentID         func() string // 主会话 id(血缘);nil/空 = 无血缘列
	Out              io.Writer     // 子代理进度输出([task] 前缀);nil = 静默
	Progress         Progress      // #49:过程上报(嵌套进度块);nil = 旧行为
	APIRetries       int           // [agent].api_retries(#63):具名 provider 的重试次数,与主模型同一套;0 = 不重试
}

// Progress 子代理过程上报口(#49):主 REPL 实现它,把每个子代理的轮次/工具
// 节点做成嵌套进度块并写主会话事件流。nil = 旧行为(只有最终报告)。
type Progress interface {
	Started(id int, prompt string)
	Turn(id, turn int)
	Tool(id int, name string, input map[string]any)
	Done(id int, report string, isErr, truncated bool)
	Cancelled(id int)
}

// ToolsetFunc 子代理工具工厂:给一扇新的权限门,产出与主会话同款的工具集。
// 主 REPL 用同一工厂建主 registry(带主门),子代理建自己的门拿同款工具。
type ToolsetFunc func(gate *permission.Gate) []tools.Tool

// tool NewTool 的实现体:持并发闸与具名 provider 缓存(随工具实例存活)。
type tool struct {
	deps   Deps
	sem    chan struct{}
	mu     sync.Mutex
	models map[string]llm.LanguageModel
	names  map[string]string
	nextID int // #49:子代理编号(每个 task 工具实例内唯一)
}

// NewTool 构造 task 工具:并发闸、具名 provider 缓存随实例存活,
// 一个 REPL 会话共用一把闸(上限 3)与一份缓存。
func NewTool(deps Deps) tools.Tool {
	t := &tool{
		deps:   deps,
		sem:    make(chan struct{}, MaxConcurrent),
		models: make(map[string]llm.LanguageModel),
		names:  make(map[string]string),
	}
	return tools.Tool{
		Name:            "task",
		Description:     "派生一个子代理同步执行独立任务,阻塞到完成并回传其最终报告(不超过 500 字)。子代理从零开始,看不到主对话历史——prompt 必须自包含全部背景与要求。适合过程冗长但结论短小的杂活。",
		Action:          permission.ActionExecute,
		ConcurrencySafe: true, // 内置 MaxConcurrent=3 并发闸 + 独立子会话/权限门,可同轮并行派发
		Properties: map[string]any{
			"prompt": map[string]any{
				"type":        "string",
				"description": "子代理的完整任务说明,自包含全部背景与要求(子代理看不到主对话)",
			},
			"model": map[string]any{
				"type":        "string",
				"description": "可选,provider 名(.minicode.toml [provider.<name>]);缺省用主模型",
			},
		},
		Required: []string{"prompt"},
		Run:      t.run,
	}
}

// run 一次 task 调用:校验参数 → model 路由 → 排队拿并发闸 → 建子会话与门 →
// 全新 messages 跑子 agent loop → 报告截断回传。
func (t *tool) run(ctx context.Context, input map[string]any) (string, bool) {
	prompt, _ := input["prompt"].(string)
	if strings.TrimSpace(prompt) == "" {
		return "错误: 缺少 prompt 参数——prompt 是子代理的全部上下文,必须自包含任务说明", true
	}
	modelName, _ := input["model"].(string)

	// #49:分配子代理编号并通知主会话开一个嵌套进度块组。
	t.mu.Lock()
	t.nextID++
	id := t.nextID
	t.mu.Unlock()
	progress := t.deps.Progress
	if progress != nil {
		progress.Started(id, prompt)
	}
	finalized := false // #49:任何早退都要让进度块收口,不能留下永远「运行中」的块
	defer func() {
		if progress != nil && !finalized {
			progress.Cancelled(id)
		}
	}()

	childModel, childModelName, err := t.modelFor(modelName)
	if err != nil {
		return fmt.Sprintf("错误: model 参数不可用: %v", err), true
	}

	// 并发闸:上限 3,第 4 个并发 task 阻塞等位;ctx 取消让位(阻塞但可打断)
	select {
	case t.sem <- struct{}{}:
		defer func() { <-t.sem }()
	case <-ctx.Done():
		return fmt.Sprintf("错误: 等待子代理并发配额被取消: %v", ctx.Err()), true
	}

	// 子会话落盘:Recorder 失败只停用记录,不拖垮子代理(rec.Path()=="" 判定)
	var events agent.EventSink
	rec := sessions.New(t.deps.SessionsRoot)
	meta := sessions.Meta{
		Cwd:             t.deps.Base,
		GitBranch:       sessions.GitBranch(t.deps.Base),
		StartedAt:       time.Now(),
		Profile:         config.Profile() + "-child",
		Model:           childModelName,
		ParentSessionID: t.parentID(),
	}
	rec.Open(meta, prompt)
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: prompt}}}}
	if rec.Path() != "" {
		events = rec
		rec.Message(msgs[0]) // 首条 user 消息照 REPL 同款入档,过程可完整回放
	}
	defer rec.Close()

	// 子代理独立权限门:同档位同规则,session grants 不共享;ask 端与主 REPL
	// 共用行源 → Ask 决策冒泡到主 REPL,确认门不被派生旁路。
	// #65:子门停在启动档位(t.deps.Mode),主门被 Shift+Tab 切走后两扇门的档位
	// 就不同了。落授权的是子门,所以问询端要经 AskForGate 按子门自己的档位
	// 标注「总是允许」批到哪。门在下面才构造:读取器被提前调用时,门将有的
	// 档位就是 t.deps.Mode,什么时候读都成立。
	var childGate *permission.Gate
	var ask permission.AskFunc
	if forGate := t.deps.AskForGate; forGate != nil {
		ask = forGate(func() permission.Mode {
			if childGate == nil {
				return t.deps.Mode
			}
			return childGate.Mode()
		})
	}
	childGate = permission.NewGate(t.deps.Mode, t.deps.Rules, ask, t.deps.Persist)
	// 权限审计(#28):子门的判定终局落进子会话事件流——子代理批了什么、
	// 拒了什么与主会话分开成档。载荷映射是显式的:会话格式归 sessions 所有。
	// rec 未开会话时 PermissionDecision 是 no-op,审计照旧是旁路。
	childGate.SetAudit(func(a permission.PermissionAudit) {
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
	childReg := tools.NewRegistry(withoutTask(t.deps.Toolset(childGate))...)

	child := &agent.Agent{
		Model:    childModel,
		System:   ChildSystemPrompt(t.deps.Base),
		Tools:    childReg,
		MaxTurns: ChildMaxTurns,
		// #61:子代理没有配置口,检测恒开——子代理失联烧 token 用户看不见,
		// 兜底比主循环更有必要;主开关 [agent].loop_detection 只管主循环。
		LoopDetection: true,
		ParallelTools: true, // 子代理并发读/搜加速(只读工具并发、写工具串行)
		// #62:子代理恒开轮边界压缩——子会话有档时 compact 事件入同一记录器,
		// 与主会话同语义;子代理跑长任务更易撞窗口,比主循环更需要。
		TurnCompactor: history.NewTurnCompactor(rec),
		Out:           t.childOut(),
		Events:        events,
		Progress:      &childProgress{outer: progress, id: id},
	}
	res := child.Run(ctx, &msgs)

	report := TruncateReport(res.Answer)
	truncated := TruncatedReport(res.Answer)
	if res.TurnLimit {
		// 收尾总结 ≠ 任务完成:由 harness 如实点名,主模型不必从字里行间猜
		// 「是全做完了还是被截断了」。#22 口径不变:部分结果也是结果,不算错误。
		report = fmt.Sprintf("[子代理已达到 %d 轮上限并收尾,任务可能未完成]\n%s", ChildMaxTurns, report)
	}
	if res.LoopDetected {
		// #61:死循环被兜底截停,同样如实点名;不是模型错误,不标 is_error。
		report = fmt.Sprintf("[子代理检测到重复的工具调用,已停止,任务可能未完成]\n%s", report)
	}
	if res.Interrupted {
		finalized = true
		if progress != nil {
			progress.Cancelled(id)
		}
		return fmt.Sprintf("错误: 子代理失败: %s", report), true
	}
	if res.Failed {
		finalized = true
		if progress != nil {
			progress.Done(id, report, true, truncated)
		}
		return fmt.Sprintf("错误: 子代理失败: %s", report), true
	}
	finalized = true
	if progress != nil {
		progress.Done(id, report, false, truncated)
	}
	return report, false
}

// childProgress 把 agent 的轮次/工具节点转成带子代理编号的上报(#49)。
type childProgress struct {
	outer Progress
	id    int
}

func (p *childProgress) TurnStart(turn int) {
	if p.outer != nil {
		p.outer.Turn(p.id, turn)
	}
}

func (p *childProgress) ToolCalled(name string, input map[string]any) {
	if p.outer != nil {
		p.outer.Tool(p.id, name, input)
	}
}

// modelFor 路由子模型:空名 = 主模型;具名 = config.LoadProvider + NewProvider。
func (t *tool) modelFor(name string) (llm.LanguageModel, string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "default" {
		if t.deps.MainModel == nil {
			return nil, "", errors.New("主模型未配置")
		}
		if t.deps.MainModelGet != nil {
			name := ""
			if t.deps.MainModelNameGet != nil {
				name = t.deps.MainModelNameGet()
			}
			return t.deps.MainModelGet(), name, nil
		}
		return t.deps.MainModel, t.deps.MainModelName, nil
	}
	return t.namedModel(name)
}

// namedModel 具名 provider:构造无网络副作用;缓存实例免重复读 toml/env。
func (t *tool) namedModel(name string) (llm.LanguageModel, string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if m, ok := t.models[name]; ok {
		return m, t.names[name], nil
	}
	sel, err := config.LoadProvider(name)
	if err != nil {
		return nil, "", err
	}
	m, err := llm.NewProvider(sel.Protocol, sel.Model, sel.BaseURL, sel.APIKeyEnv, llm.WithRetries(t.deps.APIRetries))
	if err != nil {
		return nil, "", err
	}
	t.models[name] = m
	t.names[name] = sel.Model
	return m, sel.Model, nil
}

// parentID 血缘安全取值:nil 依赖 → 空串(子会话无血缘列)。
func (t *tool) parentID() string {
	if t.deps.ParentID == nil {
		return ""
	}
	return t.deps.ParentID()
}

// childOut 子代理进度输出:带 [task] 前缀与主代理行区分;Out nil → 静默。
func (t *tool) childOut() io.Writer {
	if t.deps.Out == nil {
		return io.Discard
	}
	return &prefixWriter{w: t.deps.Out, prefix: "[task] "}
}

// withoutTask 工厂产物里剔除 task 工具:嵌套 spawn 的硬禁。
// 工厂本不该产出 task(主 REPL 的工厂不含它),这里是纵深防御。
func withoutTask(ts []tools.Tool) []tools.Tool {
	out := make([]tools.Tool, 0, len(ts))
	for _, tl := range ts {
		if tl.Name == "task" {
			continue
		}
		out = append(out, tl)
	}
	return out
}

// prefixWriter 逐行加 [task] 前缀:子代理进度行与主代理区分。
type prefixWriter struct {
	w      io.Writer
	prefix string
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	chunks := strings.SplitAfter(string(b), "\n")
	for _, chunk := range chunks {
		if chunk == "" {
			continue
		}
		if _, err := io.WriteString(p.w, p.prefix+chunk); err != nil {
			return 0, err
		}
	}
	return len(b), nil
}
