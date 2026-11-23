# Coding agent 模型调用重试调研

调研日期：2026-11-23。以下区分产品文档、所检查源码的行为和推论；未安装或运行这些产品验证。文档结论取自官方文档页，源码结论取自当日各仓库默认分支的文件。

## 起因

`make eval` 在 glm-5.4 上两遍未过（19/25、20/25）：并发阶段分别有 6 个和 5 个场景在第一次模型调用就失败，真实错误是中转返回 HTTP 529 `overloaded_error`（code 1305，「该模型当前访问量过大，请您稍后再试」）。把这些场景逐个单独重跑，全部通过。

当时的实现：

- anthropic 协议走 `anthropic-sdk-go` v2.9.0 的自带重试，默认 2 次，三次尝试约 1.5 秒内打完，扛不过持续几十秒的过载。
- openai-compat 协议是手写 HTTP，完全没有重试。两条协议行为不一致。
- 主循环改为不限轮之后，单次任务更长，撞上瞬时错误的概率随之上升；一次过载就让整问作废。

## Claude Code

- 瞬时故障最多重试 10 次，指数退避，之后才向用户报错。来源：[Error reference — Automatic retries](https://code.claude.com/docs/en/errors)。
- 会重试：响应开始流出之前到达的服务端错误、过载（529）、请求超时；响应完成任何部分之前的连接中断；停滞的响应流（最多一次）；临时 429 限流；输入加 `max_tokens` 超出上下文（降低 `max_tokens` 重发，降不下去就压缩）。
- 不重试：额度用尽的 429（不是限流）。输出已经开始之后的失败基本不重试；思考结束、正文或工具调用开始之前的失败最多重试两次。
- 可调：`CLAUDE_CODE_MAX_RETRIES` 默认 10；529 的退避从 500 毫秒到 32 秒（`CLAUDE_CODE_OVERLOADED_RETRY_BASE_DELAY_MS` / `_MAX_DELAY_MS`）。
- 无人值守：`CLAUDE_CODE_RETRY_WATCHDOG=1` 面向评测、CI 这类场景，对 429/529 无限重试，遇到额度类的 429 立刻失败，其余瞬时错误的默认次数提高到 300（约三小时）。
- 连续 529：用 API 密钥调用 Opus 时，第三次 529 就停下并显示 `Repeated 529 Overloaded errors`；配置了备用模型时改为切到备用模型。
- 界面显示 `Waiting for API response · will retry in`。来源：[Environment variables](https://code.claude.com/docs/en/env-vars)。

## OpenCode

- 先给错误分类：上下文超限、请求过大、内容策略、额度用尽、鉴权失败、限流、服务端故障、请求非法、未知。`isRetryable` 覆盖限流、服务端故障、没有送达的传输错误和未识别的失败；带额度字样的 429 归为额度错误，不重试；`overloaded_error` 归为服务端错误。来源：[packages/ai/src/provider-error.ts](https://github.com/anomalyco/opencode/blob/dev/packages/ai/src/provider-error.ts)。
- 节奏：从 2 秒起指数增长，单次间隔封顶 10 秒，共 10 次（约 84 秒，带抖动为 67 到 101 秒）。尊重服务端的 `retry-after`，取退避与提示的较大值，提示封顶 15 分钟。
- 网络不通（域名解析失败、无路由等）有自己的预算：2 秒到 30 秒的间隔，最长一小时，不占普通预算。连接被拒绝不在此列。
- 超时类最多重试 3 次；`x-should-retry` 响应头可以覆盖判定；按次计费的一次性生成只重试服务端没有执行过的失败，最多 3 次。
- 「从头重试一次缓冲的模型调用，失败的尝试不进入返回结果」。输出已经开始之后的流中断同样会重试。
- 每次重试发 `RetryScheduled` 事件，插件可以通过 `session.retry` 钩子改写决策。来源：[packages/core/src/model-retry.ts](https://github.com/anomalyco/opencode/blob/dev/packages/core/src/model-retry.ts)、[session/runner/retry.ts](https://github.com/anomalyco/opencode/blob/dev/packages/core/src/session/runner/retry.ts)、[session/runner/step.ts](https://github.com/anomalyco/opencode/blob/dev/packages/core/src/session/runner/step.ts)。

## pi

- 请求层照搬 OpenAI 与 Anthropic SDK 的重试策略：没有状态码（连接错误）、408、409、429、5xx 重试，`x-should-retry` 可以覆盖。等待时间依次取 `retry-after-ms`、`retry-after`（秒数或 HTTP 日期），都没有则取 0.5 秒起翻倍、封顶 8 秒，抖动最多缩短 25%。服务端要求的等待超过 `maxRetryDelayMs`（默认 60 秒）时立刻失败。
- 退避等待做成可以被 abort signal 打断。源码注释说明原因：SDK 内置重试的计时器不理会 AbortSignal，所以调用方要让 SDK 用 `maxRetries: 0`，再用这个助手包一层。来源：[packages/ai/src/utils/provider-retry.ts](https://github.com/earendil-works/pi/blob/main/packages/ai/src/utils/provider-retry.ts)。
- agent 层另有 `retryAssistantCall`，策略来自设置（`enabled`、`maxRetries`、`baseDelayMs`、`maxAgentDelayMs`）。判定时先看不重试的特征：额度、计费、套餐上限，其中点名了智谱（open.bigmodel.cn）的 1308——套餐额度用尽，以 HTTP 429 返回，要几小时后才重置；再看可重试的特征：`overloaded`、`rate limit`、429/500/502/503/504、`service temporarily unavailable` 等。来源：[packages/ai/src/utils/retry.ts](https://github.com/earendil-works/pi/blob/main/packages/ai/src/utils/retry.ts)。

## anthropic-sdk-go（minicode 改前的实际行为）

v2.9.0 的请求层默认 `MaxRetries: 2`。重试：没有响应（连接错误）、`x-should-retry`、408、409、429、5xx 及以上。等待时间优先取 `Retry-After` / `Retry-After-Ms`，否则 0.5 秒起翻倍、封顶 8 秒，抖动最多缩短 25%。等待期间调用方的 ctx 结束就停止。来源：模块内 `internal/requestconfig/requestconfig.go`。

## 对照

| | Claude Code | OpenCode | pi | minicode（改前） |
| --- | --- | --- | --- | --- |
| 默认次数 | 10 | 10 | 由设置决定 | anthropic 路 2 次；openai-compat 路 0 次 |
| 重试什么 | 5xx、529、超时、断连、临时 429 | 限流、服务端故障、未送达的传输错误 | 408、409、429、5xx、连接错误 | 同 pi 的清单，仅 SDK 路 |
| 不重试 | 额度用尽的 429、鉴权失败 | 额度、鉴权、请求非法、上下文超限 | 额度与计费类错误，含智谱 1308 | 429 一律重试 |
| 退避 | 529 为 0.5 秒到 32 秒 | 2 秒起，单次封顶 10 秒 | 0.5 秒起翻倍，封顶 8 秒 | 0.5 秒起翻倍，封顶 8 秒 |
| 服务端等待提示 | 遵守 | 遵守，封顶 15 分钟 | 超过 60 秒立刻失败 | 遵守 |
| 输出已开始后 | 基本不重试 | 中断的流也重试 | 未查到 | 不重试 |
| 让用户看见 | 界面显示等待时间 | 发 `RetryScheduled` 事件 | 未查到 | 无 |
| 无人值守 | `RETRY_WATCHDOG` 无限重试 | `retry.enabled` 配置 | `settings.retry` 配置 | 无 |

三家的共同点：

- 重试放在请求层，agent loop 只看到最终的失败。
- 只重试瞬时错误，额度和鉴权类绝不重试。
- 指数退避加抖动，并尊重服务端的等待提示。
- Ctrl-C 能立刻打断等待。

## 对 minicode 的启示与决议

共同做法足够清楚，可以照做；和三家不同的地方是针对单用户 CLI 的取舍，逐条写明。

2026-11-23 决议（#63）：

- 重试做成 `NewProvider` 的装饰器，两协议共用一份策略；anthropic 客户端关闭 SDK 自带重试，避免两套叠加。
- 重试 HTTP 408、409、429、5xx，以及连接被重置、读到一半断掉、单次尝试超时。
- 不重试：调用方取消、其余 4xx、额度类 429（智谱 1308、`insufficient_quota` 等）、连接被拒绝与域名解析失败、认不准的错误。后两类是有意区别于 OpenCode 和 Claude Code 的地方：对单用户工具，配置错误和服务没起来应当立刻报出来，重试只会把「马上报错」变成「干等三分钟再报错」。
- 退避 1 秒起翻倍，单次封顶 30 秒，抖动只缩短不拉长；遵守 `Retry-After` 与 `retry-after-ms`，服务端要求超过 60 秒的不再重试，并在错误里写明。
- 流式调用只在还没有向调用方交出任何事件时重试，有输出之后原样上抛。
- 配置口 `[agent] api_retries`：缺省 10，0 表示关闭，负值点名报错。评测最高 20 次，无人值守时多等一会儿没有代价；仍受每个场景 3 分钟超时的约束。
- 每次重试落一行暗级提示（`✦ HTTP 529,3s 后重试 2/10`），等待可以被 Ctrl-C 打断。
- 暂不做：无限重试的 watchdog 模式、备用模型回退、重试事件写入会话事件流。
