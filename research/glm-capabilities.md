# GLM 中转能力盘点:流式 / 缓存 / 计费(票 #4)

- 日期:2026-11-16
- 后端:智谱 GLM anthropic 兼容端点(`open.bigmodel.cn/api/anthropic`,即 `ANTHROPIC_BASE_URL` 所指)
- 模型:`glm-5.3-flash`(`ANTHROPIC_MODEL` 原值 `glm-5.3-flash[1M]`,见下文「附加发现」)
- 方法:用本仓 `.venv`(anthropic-python SDK 2.8.0)写最小探针逐项实测;探针脚本按纪律只存 `/tmp`,不进 git。token 全程只以环境变量引用,未出现在任何输出。
- 花费:全部探针约 8 次调用、合计 ~7k input / ~300 output tokens(max_tokens 均 ≤128)。

## 结果总表

| # | 能力 | 结论 | 一句话证据 |
|---|------|------|-----------|
| 1 | 流式(`stream=True` / `messages.stream`) | **支持** | SSE 事件序完全符合 Anthropic 规范,TTFT 秒级 |
| 2 | prompt caching(`cache_control`) | **部分支持**(参数兼容,实效为零) | `cache_control` 被静默接受,但 `cache_read_input_tokens` 恒为 0、`cache_creation*` 恒为 null |
| 3 | `count_tokens` | **支持** | 与真实调用 `usage.input_tokens` 零偏差(353 vs 353) |
| 4 | Message Batches | **不支持** | 404 `{"detail": "Not Found"}`(且错误体不是 anthropic 信封) |
| 5 | usage 计费字段 | **支持**(核心字段可靠,扩展字段 nullable) | `input_tokens`/`output_tokens` 真实有效;`service_tier` 时有时无 |
| 6 | 流式下 tool calling | **支持** | `input_json_delta` 拼装出合法 JSON,`stop_reason=tool_use`,块完整 |

---

## 1. 流式 — 支持

两种姿势都通过:

- `client.messages.create(..., stream=True)`:原始 SSE 事件流。
- `client.messages.stream(...)`:SDK helper,额外产出 processed 事件。

原始事件序为规范的 Anthropic 流:

```
message_start → content_block_start → content_block_delta×N → content_block_stop → message_delta → message_stop
```

delta 类型实测出现过:`text_delta` / `thinking_delta` / `signature_delta` / `input_json_delta`。注意:helper 流里看到的顶层 `thinking`、`signature`、`input_json` 事件是 **SDK 加工产物**(对应规范的 `thinking_delta` 等),不是中转私货;线上协议本身规范内。

**关键坑:thinking 默认开启。** `glm-5.3-flash` 在该端点默认先输出 thinking 块:`max_tokens=64` 的请求,64 个 delta 全是 `thinking_delta`,可见文本为空,`stop_reason=max_tokens`。

- `thinking={"type": "disabled"}`:**被接受且生效**——纯文本输出,且更快(1.5s vs 3.4s)。
- `thinking={"type": "enabled", "budget_tokens": 256}`:参数被接受但**预算不生效**(仍然 128 个 thinking delta 吃光额度)。疑似 budget 被忽略或语义不同,别依赖。

**对流式输出票的影响:**

- Go 端可直接按官方 SSE 规范解析,但**必须给 `thinking` 块留渲染位**(默认就有),并提供 thinking 开关(默认关,或留给用户配置)。
- 默认开 thinking 意味着「小 `max_tokens` 必然截断成纯思考」,任何探活/健康检查请求要么关 thinking,要么给足预算。

## 2. prompt caching — 部分支持(参数兼容,实效为零)

两轮实测,系统块与用户消息块两种挂法:

- `cache_control: {"type": "ephemeral"}` 挂 system text block,同 payload 连发两次:`cache_read_input_tokens` 两次均 **0**,`cache_creation` / `cache_creation_input_tokens` 均 **null**;第二次 `input_tokens=3538` 仍全价。
- 挂 user message 内容块 + 间隔 3s 再发:结果相同(0 / null)。

即:请求形状完全兼容(不报 400),但从 usage 上**观察不到任何缓存命中或缓存写入**。计费侧是否有隐性折扣无法从 API 侧证实。

**对成本显示票的影响:**

- 成本模型**不能假设缓存折扣存在**;`cache_read_input_tokens` 字段要解析(万一哪天非 0),但当前按 0 计。
- prompt 策略(如稳定 system 前缀)目前不带来省钱效果,不值得为缓存做工程牺牲。

## 3. count_tokens — 支持

`client.messages.count_tokens(model, messages, system)` 正常返回,0.4s。与同 payload 真实调用对比:`353 vs 353, delta=0`,精度可信。

**影响:** Go provider 抽象里可以提供「发送前预估成本」能力,口径与实际计费一致。

## 4. Message Batches — 不支持

`client.messages.batches.create(...)` → HTTP 404,响应体 `{"detail": "Not Found"}`——**FastAPI 风格错误体,不是 anthropic 错误信封**(`{"type":"error","error":{...}}`)。

**对 provider 抽象票的影响:**

- 能力探测不能只看 anthropic 信封错误;不存在的路由返回的是框架层 404,Go 端错误解析要兼容两种形状。
- Batches 在 GLM provider 上应标记为不支持(编译期能力表,而非运行时试错)。

## 5. usage 字段盘点(成本显示的口径)

一次普通调用(禁 thinking)的完整 usage:

```json
{
  "cache_creation": null,
  "cache_creation_input_tokens": null,
  "cache_read_input_tokens": 0,
  "inference_geo": null,
  "input_tokens": 17,
  "output_tokens": 28,
  "output_tokens_details": null,
  "server_tool_use": {"web_fetch_requests": null, "web_search_requests": 0},
  "service_tier": "standard",
  "speed": null
}
```

- **可靠核心:`input_tokens`、`output_tokens`**——数值真实、逐轮递增(与原型 `agent.py` 的累加口径一致)。
- 其余字段是新版 schema 的回显:**一律按 nullable 对待**。实测 `service_tier` 在多数调用为 `"standard"`,但流式 tool 调用那一次为 `null`——同一端点都不稳定。
- 响应顶层还有 `container` / `diagnostics` / `stop_details` 三个扩展字段,实测恒为 `null`。
- `id` 格式:`msg_<日期时间+hex>`(如 `msg_202611161548...`),不是官方 base62 形;`model` 字段回显 `glm-5.3-flash`。

**对成本显示票的影响:**

- 成本公式:`cost = input_tokens × 单价_in + output_tokens × 单价_out`;`cache_read/creation` 乘各自折扣价、当前为 0(公式保留,天然向前兼容)。
- Go 结构体除 `input_tokens`/`output_tokens` 外全部 `*int64`/`*string` 指针或 `json.RawMessage`,别让 null 炸了解析。

## 6. 流式下的 tool calling — 支持

`tools=[get_weather]` + 流式,全链路完整:

- `content_block_start`:`{index: 0, type: "tool_use", name: "get_weather"}` ✓
- 6 个 `input_json_delta` 增量拼出 `{"city":"北京"}`,合法 JSON ✓
- 最终块:`input` 已解析为 `{'city': '北京'}`,`stop_reason=tool_use` ✓
- `usage.input_tokens=176`(工具 schema 正确计入)✓

一个格式差异:tool_use id 是 **`call_6e7d2b0e...`(OpenAI 风格)**,不是官方 `toolu_` 前缀——中转在上游走了 OpenAI 协议再翻译回 anthropic 形状。

**影响:** Go 端不要校验 id 前缀;`tool_use_id` 原样回传即可(原型 `agent.py` 的非流式全链路已验证 round-trip 可用)。并行工具调用未单独实测,流式多块场景留待实现时验证。

---

## 附加发现(探针过程的副产品)

1. **`ANTHROPIC_MODEL` 的 `[1M]` 后缀 API 不认**:原值 `glm-5.3-flash[1M]` 直接发会得到 `400 {"error":{"type":"invalid_request_error","code":"1211","message":"[1211][模型不存在,请检查模型代码。]"}}`。后缀是 Claude Code 客户端的 1M 上下文标记,发送前要剥掉——原型 `config.py` 已这么干,**Go 版必须移植此逻辑**。
2. **两种错误形状并存**:`/v1/messages` 上的业务错误走 anthropic 信封(含 `request_id`,可入日志排障);不存在的路由走框架 404。Go 错误处理要双形状兼容。
3. **thinking 管控是成本第一杠杆**:默认开 thinking 时,输出 token 大头进思考;`disabled` 后延迟近半。对 flash 档模型做 code agent,建议默认关、复杂任务可配开(但 budget_tokens 不可信)。

## 对三张设计票的汇总输入

- **流式输出票**:SSE 规范内可直接解析;UI 必须处理 thinking 块;默认 `thinking=disabled`。
- **成本显示票**:成本口径 = `input_tokens` + `output_tokens` 两个字段;缓存字段解析但按 0 计;单价按智谱 flash 档牌价配置。
- **provider 抽象票**:能力用编译期能力表(streaming / count_tokens / caching=假支持 / batches=无);错误解析双形状;模型名剥 `[...]` 后缀;tool id 不做前缀假设。

## 复现

探针脚本(自包含,从 `secret.env` 读 env,不打印密钥)在 `/tmp/glm-probes/`:p1_stream / p1b_thinking / p2_cache / p2b_cache_user / p3_count_tokens / p4_batch / p5_usage / p5b_extras / p6_tool_stream。运行:

```bash
/home/river/work/Python/mini-agent/.venv/bin/python /tmp/glm-probes/p1_stream.py
```
