# opencode 架构解剖:mini-agent Go 重建可借鉴什么

> 研究票 #3 · 2026-11-16
>
> **对象澄清(已核实,修正票面前提)**:"opencode" 实际是两个项目。
> - [anomalyco/opencode](https://github.com/anomalyco/opencode)(原 `sst/opencode`,已迁 org)是 **TypeScript** 项目,活跃 —— 不是 Go。
> - 真正的 Go code agent 是 `opencode-ai/opencode`(README 顶部标注 "Archived: Project has Moved"),原班人马延续开发,现名 **[charmbracelet/crush](https://github.com/charmbracelet/crush)**(~29k stars,活跃)。
>
> 本报告以 crush 源码为准:克隆自 main @ `0f9de6a`(2026-11-15);其 provider 抽象在外置库 charm.land/fantasy @ `579e435`(v0.48.1)。文内文件路径相对各自仓库根。结论按「直接可借 / 参考即可 / 不适用」三档标注,视角是 mini-agent(单用户个人 CLI code agent,Go)。

## 1. Package / 模块划分

crush 顶层极简:`main.go` 是薄壳(仅 pprof 开关 + `cmd.Execute()`),其余全在 `internal/`,无 `pkg/`,无顶层 `tui/`:

```
internal/
  agent/            # 核心编排(~40k 行,含子包):Run/Summarize/排队/调度
    tools/          # 内置工具(bash/edit/view/rg/todos/lsp*/web*/mcp…),每个工具配 .md(.tpl) 描述模板
  agent/hyper       # 自家托管 provider 适配
  message/          # 消息模型 + typed parts 序列化 + 持久化服务
  session/          # 会话服务(含子会话)
  permission/       # 确认门(单文件 492 行)
  config/           # crush.json 解析、模型解析、路径解析
  db/               # SQLite:goose 迁移(embedded SQL)+ sqlc 生成查询
  pubsub/           # 泛型事件总线(全项目神经系统)
  csync/            # 并发安全容器(Map 等)
  hooks/ skills/ lsp/
  ui/               # TUI(~69k 行,最大包,bubbletea)
  server/ client/ proto/  # client/server 架构(后加)
  cmd/ app/         # cobra 命令 + 组合根 app.New(依赖装配)
```

要点:
- **LLM/provider 抽象整体外置**为独立库 `charm.land/fantasy`:provider 协议适配、统一消息模型、agent 步进循环都在 fantasy;crush 自己只做「会话编排 + 工具 + 权限 + UI」。
- 小工具包自给:`pubsub`(事件总线)、`csync`、`stringext`、`fsext`、`filepathext` —— 形状简单,直接照抄。
- `client/server` 是后期加的:TUI 是后台 server(unix socket `crush-<uid>.sock`)的客户端,支持 headless run、多客户端、stale server 竞态恢复(`internal/cmd/root.go` 里一大块处理代码)。

结论:
- 【直接可借】internal 领域划分(agent/tools/message/session/permission/config/db/pubsub/ui);pubsub、csync 小件。
- 【参考即可】把 provider 层拆成独立 module:个人项目先写成 `internal/llm`,接口稳定后再拆;crush 的包边界就是现成的拆分线。
- 【不适用】client/server 三件套(server/client/proto):crush 需要它是为 daemon 常驻 + 多客户端;单用户 CLI 全部 in-process,省掉整层 RPC 与竞态恢复。

## 2. Agent loop 的组织

分两层,职责干净:

**内层 `fantasy.Agent.Stream`**(`fantasy/agent.go`)——纯步进循环,不知道会话/存储/UI:

```
for step := 0; ; step++ {
    PrepareStep(...)        // 每步可换 model/tools/system/messages(可选项)
    model.Stream(...)       // 流式拉取 StreamPart(*_start/_delta/_end 三段式)
    收集 tool calls         // 校验参数;坏 JSON 可走 validateAndRepairToolCall 修复
    executeTools            // 仅 Info().Parallel==true 的工具并发(semaphore=5);
                            // 结果按模型调用顺序重排,不按完成顺序
    追加 responseMessages
    if any StopCondition(steps) { break }
    if finishReason != ToolCalls { break }
}
```

**外层 `crush sessionAgent.Run`**(`internal/agent/agent.go`,约 780 行)——会话级编排:

- 每会话一把 mutex + 调用队列:用户消息在忙时入队,下一轮 `PrepareStep` 里 drain 并入当前 turn(不打断、不新开 run);取消按序号裁剪队列。
- 权限注入:工具包内自调 permission service;`hookedTool` 包装 PreToolUse/PostToolUse hooks(subagent 不触发 hooks)。
- 流式事件即时落库(message service 内有 pending state + debounce flush)。
- **终止 = StopCondition 组合**(`fantasy/agent.go:34-98` 内置构造器 `StepCountIs/HasToolCall/FinishReasonIs/MaxTokensUsed`):
  - 上下文剩余 token ≤ 阈值 → 置 `shouldSummarize`,run 正常结束后自动 `Summarize`(单独一次小模型调用把历史压缩成摘要)。阈值:窗口 >200k 留 20k buffer,否则 20% 窗口(`internal/agent/agent.go` 顶部常量)。
  - `hasRepeatedToolCalls`:滑动窗口内重复工具调用检测,防死循环。
  - `StopTurn`:工具响应可声明致命,终止整个 run。
- 工具错误一律**非致命**:error 转成 error result 给模型继续;panic 由 `runToolSafely` recover 转错误响应(`fantasy/agent.go:860`)。
- 收尾细节:标题生成、usage/cost 统计走后台 goroutine;run 结束的落库用 `context.WithoutCancel` + 5s 超时,保证取消后收尾仍完成。

结论:
- 【直接可借】两层结构(外层薄编排 + 内层纯循环);函数式 StopCondition;自动 compact 阈值公式;loop detection;工具错误非致命 + panic 兜底;`WithoutCancel` 收尾。
- 【参考即可】忙时调用排队 fold(单用户 TUI 有用,可先简化为「运行中,消息已排队」);PrepareStep 每步换工具(有 MCP 动态加载才需要)。

## 3. Provider 抽象层

在 fantasy 库,两级接口,方法面极窄(`fantasy/provider.go`、`fantasy/model.go`):

```go
type Provider interface {
    Name() string
    LanguageModel(ctx context.Context, modelID string) (LanguageModel, error)
}
type LanguageModel interface {
    Generate(context.Context, Call) (*Response, error)
    Stream(context.Context, Call) (StreamResponse, error)  // StreamResponse = iter.Seq[StreamPart]
    GenerateObject(...); StreamObject(...)                 // 结构化输出
    Provider() string; Model() string
}
```

- **统一中间表示**:Message / ResponseContent(text/reasoning/tool-call/tool-result/file)/ StreamPart(text、reasoning、tool-input 各三段式 + tool_call/tool_result/finish/error/keepalive)/ Usage / FinishReason。流式用 Go 1.23 `iter.Seq`(range-over-func),无 callback 地狱。
- **ProviderOptions(map)是逃生舱**:各协议私有参数(cache control、reasoning effort 等)不进统一接口,按 provider 命名空间透传。
- `fantasy/providers/`:anthropic、openai、**openaicompat**(通用 OpenAI 兼容协议,一个实现吃遍所有第三方中转/本地推理服务)、openrouter、google、bedrock、azure、kronk、vercel。
- **模型目录外置** `charm.land/catwalk/v3`:集中管理 provider/model 元数据、定价、能力位(vision/audio/reasoning);用户 config 只存引用。
- 工具协议(`fantasy/tool.go`):`ToolInfo{Name, Description, Parameters(JSON Schema), Required, Parallel}`;`AgentTool` 接口 = `Info()/Run()/ProviderOptions()/SetProviderOptions()`;`NewAgentTool[TInput any]` 泛型助手从函数自动生成 schema。`ToolResponse.IsError`(非致命)与 `StopTurn`(致命)分离。

结论:
- 【直接可借】接口形状(两级 Provider→LanguageModel、窄方法面);统一中间表示 + `iter.Seq` 流式;ProviderOptions 逃生舱;**openaicompat 路线** —— mini-agent 接智谱 GLM 中转就走「OpenAI 兼容端点 + 自定义 base URL」,再加 anthropic 原生实现,两个 provider 覆盖绝大多数场景。
- 【参考即可】直接依赖 fantasy 本体:仍在快速演化(v0.48),个人项目建议自写薄层、形状照抄,降低外部版本耦合;GenerateObject 暂用不到可先不实现。
- 【不适用】bedrock/azure/vertex 等多云支持。

## 4. 权限 / 确认模型

单文件 `internal/permission/permission.go`(492 行,接口+实现+事件都在内),设计完整且解耦:

- **三模式**:`Normal`(逐个问)/ `Yolo`(不问,拒危险命令)/ `Sysadmin`(不问不拒);TUI 可热切换,pubsub 广播变更。
- **静态白名单**:crush.json `permissions.allowed_tools: []`,条目 `"tool"` 或 `"tool:action"`(如 `bash:execute`、`view`);另有 `disabled_tools` 与 per-agent override(coder/plan/task 各自 allowed_tools,plan 模式天然更严)。
- **动态会话级 grants**:`PermissionKey{SessionID, ToolName, Action, Path, Grant}` 存内存 Map,重启即失效(无「永远允许」)。**bash 的 GrantKey 是完整命令**而非工作目录 —— 批准 `ls` 不会连带批准后续 `sudo`;文件类工具 Path 即语义,GrantKey 留空。
- **Request 流水线**(`Request(ctx, opts)`):mode 检查 → 白名单 → PreToolUse hook 预批(ctx 带 toolCallID,防伪造重放)→ 会话 auto-approve → 会话 grant → 挂起 pending(uuid 单次 ID)→ **pubsub 广播给 UI,调用方在 channel 上阻塞等待**。工具只管问,谁来答是 UI 的事,完全解耦。
- 并发正确性:`resolve` 原子 take pending(first-wins),Grant/Deny/GrantPersistent 三路都过它;取消的 turn 广播 `Cancelled`,不留悬挂请求。
- **action 语义由工具自报**:bash→`execute`,edit/write→`write`;权限粒度跟着工具声明走,permission 包不知道工具细节。工具在 Run 内自调 `Request`,如 `internal/agent/tools/bash.go:296-305`(Action: "execute", GrantKey: params.Command)。

结论:
- 【直接可借】整套:Service interface + pending/channel 等待 + pubsub 解耦;`tool:action` 白名单格式;GrantKey=命令语义;三模式。492 行是绝佳「抄写」模板,mini-agent 的 permission 包可做到同级大小。
- 【参考即可】PromptObserver 审计接口(可后加);hook 预批(等 hooks 系统引入再加)。
- 【不适用】——(first-wins 竞态处理在单 TUI 下退化,但实现便宜,照抄不亏)

## 5. 会话存储格式

SQLite 单文件(`$XDG_DATA_HOME` 或 `~/.local/share/crush/crush.db`),纯 Go driver(modernc.org/sqlite,ncruces WASM 版为备选,均零 cgo、交叉编译友好)。goose 迁移(embedded SQL)+ sqlc 生成类型安全查询(`internal/db/`)。

三张主表(`internal/db/migrations/20250424200609_initial.sql`):

```sql
sessions(id TEXT PK, parent_session_id, title, message_count,
         prompt_tokens, completion_tokens, cost, updated_at, created_at)
messages(id TEXT PK, session_id FK, role, parts TEXT DEFAULT '[]',
         model, created_at, updated_at, finished_at)
files(id TEXT PK, session_id FK, path, content, version, ...)  -- 每会话文件快照
```

- **一条 assistant 消息 = parts JSON 数组**(TEXT 列,`partWrapper{Type, Data}`):text / reasoning / tool_call / tool_result / finish / shell_command / sub_agent_report 等 typed parts(`internal/message/message.go:626`)。跨协议原样保留 reasoning 等中间产物,回放/分叉从 parts 重建。
- **files 表**记录工具改过的文件内容 + 版本号,支撑 diff 展示与撤销回滚。
- **子会话模式**:`parent_session_id` —— subagent(task)与标题生成各开子 session(`session.CreateTaskSession/CreateTitleSession`),主会话历史不被污染。
- 辅助表:read_files(读文件去重)、todos(JSON 存储经 marshalTodos)、mcp_disabled_servers、disabled/enabled_skills。
- token/cost 聚合冗余在 sessions 列上,列表页免聚合查询。

结论:
- 【直接可借】几乎全部:三表 schema、parts JSON 设计、files 快照表、goose+sqlc 组合、子会话模式。六个问题里性价比最高的一块。
- 【参考即可】cost/token 聚合列与触发器(初期可省);read_files 去重(视需要)。

## 6. TUI 结构

选型:**bubbletea v2 + lipgloss v2 + bubbles v2**(textarea 等)+ **glamour v2**(markdown 渲染,带增量缓存)+ `x/ansi`(ANSI 安全的宽度/截断)。事件桥:`pubsub broker → 带 coalesce 的 tea.Msg channel → program.Send`(`internal/app/app.go` 的 `setupEvents/subscribe`)。

分层(`internal/ui/`,~69k 行,全项目最大包;结构见其自带 `AGENTS.md`):

- `model/ui.go` 顶层 model:布局矩形计算、全局状态机(onboarding/init/landing/chat)、focus 管理、巨型 `switch msg.(type)` 路由、dialog overlay 栈编排。
- `chat/`:消息流渲染,**每种工具类型一个渲染文件**(bash.go、file.go、fetch.go、mcp.go、diagnostics.go、agent.go…),`messages.go` 调度;markdown 经 glamour 增量渲染缓存。
- `dialog/`(overlay 栈,权限确认是其中一种)、`completions/`、`attachments/`、`styles/`。
- 新版引入 **Ultraviolet(uv.ScreenBuffer)混合渲染**:顶层算出 layout 矩形(header/main/editor/sidebar/status/pills),组件 Draw 进子区域,`canvas.Render` 拍平给 bubbletea —— 为长会话/大 diff 的区域级重绘。
- 工程细节:`internal/ui/AGENTS.md` 是写给 AI 协作者的硬规约 —— Update 里不做 IO(一律 tea.Cmd)、状态只在 Update 改、ANSI 操作必须走 x/ansi。

结论:
- 【直接可借】(a) bubbletea+lipgloss 选型(charm 生态成熟,crush 验证了 Go TUI code agent 的可行性);(b) 每工具类型一个渲染组件;(c) pubsub→tea.Msg 桥接 + 事件 coalesce;(d) dialog overlay 栈装权限确认;(e) 写一份 ui/AGENTS.md 规约。
- 【参考即可】Ultraviolet 区域重绘:初期纯 `View()` 字符串拼接够用,会话长了再上;glamour 全量渲染慢,必须借鉴其增量缓存思路。

## 7. 汇总:给 Go 骨架票(#2)的清单

```
main.go                      # 薄壳
internal/
  llm/        # provider:openaicompat(GLM 中转/OpenAI 兼容)+ anthropic;接口照 fantasy 形状
  agent/      # 外层编排:Run/StopCondition/自动 compact/loop detection
  tools/      # bash/edit/read/grep/glob…;每工具一个 .md 描述模板(embed)
  message/    # typed parts + JSON 序列化 + 持久化服务
  session/    # 会话服务(含子会话)
  permission/ # 三模式 + tool:action 白名单 + 会话 grants
  config/     # json config + JSON Schema
  db/         # SQLite + goose 迁移 + sqlc
  pubsub/ csync/   # 小件照抄
  ui/         # bubbletea v2 + lipgloss v2
```

高价值依赖(均为 crush 验证过的版本):charm.land/bubbletea|lipgloss|bubbles v2、modernc.org/sqlite、goose、sqlc。
不引入:server/client/proto 三件套、catwalk(内置小模型表)、Ultraviolet、fantasy 本体(形状自写)。

**最优先抄的三件**:① fantasy 接口形状 + openaicompat 路线(直通 GLM 中转);② permission 包整体设计;③ SQLite + parts JSON 会话存储。
