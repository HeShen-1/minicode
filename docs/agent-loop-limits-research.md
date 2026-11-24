# Coding agent 循环轮数调研

调研日期：2026-11-23（同日复核并补充）。以下区分产品文档、所检查源码的行为和推论；未安装或运行这些产品验证。文档结论取自官方文档页，源码结论取自当日各仓库默认分支的文件。

## Claude Code

- CLI 的 `--max-turns` 限制 agentic turns，只适用于 print 模式；官方文档明确默认不限制。另有 `--max-budget-usd` 按估算费用封顶，同样仅 print 模式。来源：[CLI reference](https://code.claude.com/docs/en/cli-reference)。
- Agent SDK 的 `max_turns` / `maxTurns` 与 `max_budget_usd` / `maxBudgetUsd` 默认都不限制；显式设置的上限触发时返回 `error_max_turns` / `error_max_budget_usd`，不应当作成功完成，底层进程以非零码退出，可 resume 续跑。SDK 文档的态度：不限轮适合范围明确的任务，开放式提示可能跑很久，生产环境建议设预算。来源：[How the agent loop works](https://code.claude.com/docs/en/agent-sdk/agent-loop)。
- 交互模式没有轮数上限；上下文接近窗口时自动压缩。单个文件或工具输出过大、导致压缩后立刻再满时，自动压缩几次后改为报错，不再循环。用户可随时按 Esc 打断，也可在模型干活时排队插话。来源：[How Claude Code works](https://code.claude.com/docs/en/how-claude-code-works)。

## OpenCode

- 官方 Agent 配置允许用正数 `steps` 设置模型步数上限；最后一步移除工具并让模型用文字总结，新用户输入重置计数。来源：[Agents — Steps](https://opencode.ai/docs/agents/#steps)。
- 源码：`steps` 是可选字段，运行器仅在显式配置时生效（`stepLimitReached = agent.steps !== undefined && step >= agent.steps`）；全仓搜索未见内置 agent（build / plan / general / explore）设置 `steps`，即默认不限。来源：[session/runner/llm.ts](https://github.com/anomalyco/opencode/blob/dev/packages/core/src/session/runner/llm.ts)、[schema/src/config/agent.ts](https://github.com/anomalyco/opencode/blob/dev/packages/schema/src/config/agent.ts)。
- 撞线方式：把 `MAX_STEPS_PROMPT` 作为一条 assistant 消息追加进本次请求，并设 `toolChoice: "none"`（保留工具定义以维持缓存前缀）；模型若仍请求工具，得到工具错误「Tools are disabled after the maximum agent steps」。该提示词要求模型说明：已达步数上限、已完成的工作、未完成的任务、下一步建议。每步调用模型前先尝试压缩。来源：[session/runner/max-steps.ts](https://github.com/anomalyco/opencode/blob/dev/packages/core/src/session/runner/max-steps.ts)、[session/runner/step.ts](https://github.com/anomalyco/opencode/blob/dev/packages/core/src/session/runner/step.ts)。
- 内置子代理（general / explore）在后台运行、不阻塞父代理，同样未设 `steps`。

## Pi coding agent

- 所查看的核心循环是 `while (true)`，依据工具调用和待处理消息继续执行；退出路径只有：模型 `stopReason` 为 error / aborted、整批工具结果声明终止、运行时 `finishTurn` 钩子决定结束、或既无工具调用也无待处理消息。这段循环没有轮数计数上限。此结论仅覆盖所链接的核心循环，不排除扩展另设限制。来源：[agent-loop.ts](https://github.com/earendil-works/pi/blob/main/packages/agent/src/agent-loop.ts)。
- 配套机制：每轮开始与结束后轮询 steering 消息（用户可在模型干活时插话）；外层循环消费 follow-up 消息；模型输出被 token 上限截断（`stopReason === "length"`）时，该消息里的工具调用全部按失败回传而不执行。
- 对 print 模式增加轮数上限的请求，维护者建议通过扩展按需实现。来源：[Pi issue #1898](https://github.com/earendil-works/pi/issues/1898)。

## crush / fantasy（minicode 主循环的设计原型）

- `fantasy.Agent.Stream` 的步进循环是 `for stepNumber := 0; ; stepNumber++`，没有内建上限；提供可组合的 `StopCondition`：`StepCountIs`、`HasToolCall`、`HasContent`、`FinishReasonIs`、`MaxTokensUsed`。来源：[fantasy agent.go](https://github.com/charmbracelet/fantasy/blob/main/agent.go)。
- crush 主循环接了两个停止条件（全仓搜索未见使用 `StepCountIs`）：上下文余量低于阈值时置 `shouldSummarize`，停下内层循环去自动摘要；死循环检测 `hasRepeatedToolCalls` 取最近 10 步，任一「工具名 + 入参 + 输出」的哈希签名出现超过 5 次即停止。来源：[crush loop_detection.go](https://github.com/charmbracelet/crush/blob/main/internal/agent/loop_detection.go)、[crush agent.go](https://github.com/charmbracelet/crush/blob/main/internal/agent/agent.go)。

## 对照

| | 主循环默认 | 可选上限 | 撞线表现 | 防失控机制 |
| --- | --- | --- | --- | --- |
| Claude Code | 不限 | `--max-turns`、`--max-budget-usd`（仅 print） | `error_max_turns`，非零退出，可 resume 续跑 | 打断、运行中插话、自动压缩、压缩抖动保护 |
| OpenCode | 不限 | 每个 agent 的 `steps` | 最后一步停用工具，强制文字总结 | 中止、每步前压缩 |
| pi | 不限 | 无（用扩展实现） | 无 | abort、steering / follow-up、截断输出的工具调用不执行 |
| crush | 不限 | 未接 `StepCountIs` | 无 | 自动摘要、重复工具调用检测 |
| minicode（本次之前） | 20 轮硬上限 | 无 | `(撞到 20 轮循环上限,强制停止)` | 上限本身、Ctrl-C / Esc 打断、对话边界压缩 |

## 对 minicode 的启示与决议

固定的低轮数上限并非完成任务的必要条件：四家默认都不限轮，上限只作为可选护栏。无轮数上限不代表执行必然完成——模型可能反复调用工具，消耗时间与费用，所以取消上限的同时要看清现有的退出路径（取消、模型调用失败、正常结束）和缺失的兜底。

2026-11-23 决议：

- 主循环默认不限轮（`Agent.MaxTurns <= 0`），每轮开头检查取消。
- 新增配置口 `[agent] max_turns`：缺省 0 = 不限，正数 = 上限，负值点名报错。
- 配置了上限时（含子代理的 `ChildMaxTurns = 15`），最后一轮是收尾轮，做法学 OpenCode：撤掉工具清单并在 system prompt 追加收尾指令，模型用文字总结已完成 / 未完成 / 下一步。`RunResult.TurnLimit` 置位，由调用方如实说明任务可能未完成（REPL 落一行提示，task 报告点名），不指望模型自述。模型无视指令仍请求工具时不执行、不进历史，避免留下没有 tool_result 的悬空 tool_call。
- 子代理保留上限：它同步阻塞主回合，失控无人可见。撞线报告沿用 #22 的口径「部分结果也是结果」，不算错误。
- 另开 issue 跟进，不并入本次：#61 重复工具调用检测（承接原硬上限「防失控烧 token」的保护意图）；#62 轮边界压缩（每轮开头的历史以完整的 tool_result 收尾，是安全切点）。

2026-11-24 落地（#61 / #62）：

- #61：`internal/agent/loopdetect.go`，学 crush 的签名口径（工具名 + 入参 + 对应 tool_result 输出，单轮多调用合并为一个签名，无工具调用的轮次不参与）。窗口 10、阈值 5 为导出常量（REPL 提示行引用，不另开配置口）。`RunResult.LoopDetected` 与 `TurnLimit` 并列，历史以完整 tool_result 收口；配置口 `[agent] loop_detection`（缺省开），子代理恒开（无配置口：子代理失控用户看不见）。
- #62：`internal/history/turncompact.go` 的 `MaybeCompactTurn`，agent 侧经 `TurnCompactor` 接口在每轮模型调用前调用（第 1 轮跳过：那是对话边界，归 `MaybeCompact`）。阈值沿用 `CompactThresholdChars`；保留区按**回合成对**（assistant + 紧随的 tool_result user）从尾部收最近 2 回合，`TurnKeepPairs` 常量——按条数而非字符数，模型接续任务靠的是最近几次调用的完整入参/输出。事件与对话边界压缩同一类型 `Compact(0, keep, …)`，sessions 的 `splice` 本就支持 `to < len`，resume / undo / redo 不需要改动。配置口 `[agent] turn_compaction`（缺省开），子代理恒开。
