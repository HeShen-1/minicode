# 多模型供应商兼容矩阵（Provider Compatibility Matrix）

本文档说明 minicode 内置的 5 家模型预设（`anthropic`、`openai`、`deepseek`、`glm`、`openrouter`）在协议路由、流式工具调用、推理/思考字段、缓存用量口径与错误分类重试上的实际行为与测试覆盖范围。配置示例见 [CLI 使用参考](cli-reference.md#配置模型)。

## 1. 内置预设总览

| 预设 | 协议 (`protocol`) | 默认端点 (`base_url`) | 默认密钥环境变量 (`api_key_env`) | 默认模型 (`model`) | 请求路径 |
| --- | --- | --- | --- | --- | --- |
| `anthropic` | `anthropic` | `https://api.anthropic.com` | `ANTHROPIC_API_KEY`（兼容 `ANTHROPIC_AUTH_TOKEN`） | `claude-sonnet-4-6` | `/v1/messages` |
| `openai` | `openai-compat` | `https://api.openai.com/v1` | `OPENAI_API_KEY` | `gpt-5` | `/chat/completions` |
| `deepseek` | `openai-compat` | `https://api.deepseek.com` | `DEEPSEEK_API_KEY` | `deepseek-chat` | `/chat/completions` |
| `glm` | `openai-compat` | `https://open.bigmodel.cn/api/paas/v4` | `GLM_API_KEY` | `glm-4.7` | `/chat/completions` |
| `openrouter` | `openai-compat` | `https://openrouter.ai/api/v1` | `OPENROUTER_API_KEY` | `openai/gpt-5` | `/chat/completions` |

> 密钥值始终从环境变量读取，TOML 配置文件只保存环境变量名（`api_key_env`），不落明文密钥。`openai-compat` 的 `base_url` 原样拼接 `/chat/completions`（不自动补 `/v1`）。

## 2. 协议能力与字段映射矩阵

| 预设 | 流式工具调用（Streaming Tools） | 推理 / 思考字段（Reasoning / Thinking） | 缓存用量映射（Cache Usage） | 协议特有选项与兼容处理 |
| --- | --- | --- | --- | --- |
| `anthropic` | `tool_use` + `input_json_delta` 分片拼装，`content_block_stop` 定稿，`stop_reason="tool_use"` | 流式 `thinking_delta` + `signature_delta` → `EventThinking`；非流式提取 `ThinkingBlock`（多轮回传带签名块） | `cache_read_input_tokens` + `cache_creation_input_tokens`；总 `Input = input_tokens + cache_read + cache_creation`，跨 `message_start`/`message_delta` 合并 | `thinking` / `thinking_budget`（自动满足 `max_tokens > budget_tokens`）、`prompt_cache`（默认开）；拒收 `reasoning_effort` |
| `openai` | `delta.tool_calls` 按 `index`/`id` 拼装，支持分片参数与分片/回显函数名，`finish_reason="tool_calls"` 定稿 | 支持请求侧 `reasoning_effort`（`low`/`medium`/`high`）；不伪造未返回思考正文 | 流式自动发送 `stream_options: {"include_usage": true}`；读取 `prompt_tokens_details.cached_tokens`（区分未知 `nil` 与显式 `0`） | 非流式省略 `stream_options`；`cached_tokens` 为 `prompt_tokens` 子集，不重复计入 `Input`；拒收 `thinking` / `prompt_cache` |
| `deepseek` | 同 OpenAI-compat 多工具流式与非流式 round-trip | 流式 `delta.reasoning_content` → `EventThinkingDelta`；非流式 `message.reasoning_content` → `Result.Thinking` | `prompt_tokens_details.cached_tokens` 缺席时回退读取顶层 `prompt_cache_hit_tokens`（区分 `nil` 与显式 `0`） | 流式发送 `stream_options.include_usage=true`；`prompt_cache_hit_tokens` 不重复计入 `Input` |
| `glm` | 忽略中间 chunk 的空串/空白及非字符串 `finish_reason`（如 `""`、`0`、`{}`），仅非空字符串 `finish_reason` 定稿；兼容复用 `index: 0` 但 `id` 不同的多工具调用 | 流式 `delta.reasoning_content`（优先）/`delta.reasoning`；非流式同优先级提取至 `Result.Thinking` | 优先 `prompt_tokens_details.cached_tokens`，次选 `prompt_cache_hit_tokens`，缺席时 `CacheReadKnown=false` | 兼容 HTTP 200 JSON / SSE / `text/plain` 裸 JSON 错误信封（`code: "1261"\|"1308"\|429`），保留同帧 `usage`、响应头重试提示与 >8 KiB 响应体尾部信号 |
| `openrouter` | 兼容 `: OPENROUTER PROCESSING` SSE 保活注释行与复用 `index` / 分片函数名 | 流式 `delta.reasoning`（支持字符串或 parts 数组，跳过空 text part 不遮蔽回落，忽略未知对象形状不丢 chunk）；非流式同宽容解析 | 优先 `prompt_tokens_details.cached_tokens`，回退 `prompt_cache_hit_tokens` | 识别 HTTP 200 SSE / JSON / `text/plain` 中途 `{"error":{"code":429\|502\|402\|400,...}}`，保留响应头与同帧 `usage`，严格遵守 `EventError` 后绝不发射 `EventDone` |

## 3. 错误分类、重试与上下文超窗行为

所有预设统一经过 `llm.NewProvider(..., llm.WithRetries(...))` 的外层重试策略（`internal/llm/retry.go`）与超窗判定（`internal/llm/overflow.go`）。流式请求**仅在尚未向调用方产出任何正文、思考或工具调用前**允许自动重试，且在先关闭失败流并完成失败尝试审计记账后再触发下一次重试；已有输出后的中途错误原样上抛且不重放。`StatusError` 在截断 `Body` 至 8 KiB 前先对完整响应体扫描额度（如 `1308`）与超窗（如 `1261`）信号，且显式限流类型/TPM 文案（如 `"Too many tokens per minute"`）不会被误判为上下文超窗。

| 预设 | 自动重试（Transient） | 立即停止（Deterministic / Quota / Auth） | 上下文超窗（`IsContextOverflow == true`，触发压缩） |
| --- | --- | --- | --- |
| `anthropic` | HTTP `429`（遵守 `retry-after-ms` / `Retry-After`，上限 `60s`）、`5xx`、`529`、HTTP 200 SSE `overloaded_error` | HTTP `401` / `403`、`400`、`x-should-retry: false`、`Retry-After > 60s` | HTTP `400`/`413`/`422` 含 `prompt is too long` / `input is too long` 等信号 |
| `openai` | HTTP `429` 限流（含 `rate_limit_error` / TPM 文案）、`408`/`409`、`500`/`502`/`503` | HTTP `429` 含 `insufficient_quota` / `billing`、`401` / `403` / `404`、`x-should-retry: false`、`Retry-After > 60s` | HTTP `400` 含 `context_length_exceeded` / `maximum context length` |
| `deepseek` | HTTP `429` 限流、`503` 及 `5xx` | HTTP `402`（Insufficient Balance）、`401` / `403` | HTTP `400` 含 `maximum context length` |
| `glm` | HTTP `429` 瞬时限流、`5xx`、HTTP 200 信封 `code: 429` / `1305` | HTTP `429` 或 HTTP 200 信封 `code: "1308"`（套餐额度耗尽）、HTTP `401` / `403` | HTTP `400` 或 HTTP 200 JSON/SSE/`text/plain` 信封 `code: "1261"` |
| `openrouter` | HTTP `429`/`5xx`、HTTP 200 SSE/`application/json`/`text/plain` 首段输出前的 `code: 429` / `502` | HTTP `402` 或 SSE `code: 402`（额度耗尽）、已有输出后的中途错误、非 SSE/截断 JSON、纯字符串/未知错误、`401`/`403`、`x-should-retry: false` | HTTP `400` 或 HTTP 200 SSE `code: 400` 含 `maximum context length` / `prompt is too long` |

## 4. 验证边界（Offline CI vs Live Smoke Tests）

- **CI 自动化离线矩阵（Offline `httptest` Matrix）**：[`internal/llm/compat_matrix_test.go`](../internal/llm/compat_matrix_test.go)、[`internal/llm/provider_test.go`](../internal/llm/provider_test.go) 与 [`internal/runner/engine_test.go`](../internal/runner/engine_test.go) 在零外部网络调用下，核对 `config.BuiltinPresets()` 的 5 家预设配置并通过本地 `httptest.Server` 夹具验证流式/非流式多工具两轮往返、推理字段、用量/缓存口径、`stream_options` 审计捕获、HTTP 200 中途错误、重试审计顺序与超窗分类；随 `make check` 自动执行。
- **真实供应商联调（Live API Smoke Tests）**：离线夹具不替代真实供应商线上协议行为；真实 API 联调涉及凭据与费用，不在 CI 自动运行，需用户配置对应环境变量后通过 `minicode -p` 或 `make eval` 在目标供应商上实测。
