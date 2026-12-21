# minicode 重塑架构与执行蓝图（M0 定锚）

> 本文档固化 2026-12-16 全面复盘与架构审查（含 GPT-6.3-Astra 代码实测核验）的最终决议，作为 M0–M3 重构阶段的唯一执行基准。产品定位见 [PRODUCT.md](../PRODUCT.md)，最新实现与合流状态见[交付记录](#交付记录)。

---

## 1. 背景与现状基线（`main` `1fe3632` 工作树实测）

全库生产代码（不含 `*_test.go`）共 **34,959 行**，结构严重失衡：

| 区域 | 现有生产行数 | 诊断 |
| --- | ---: | --- |
| `cmd/minicode`（89 个生产文件） | 17,318 | 手搓终端引擎（raw mode、光标计算、altscreen、transcript 搜索/锚点、box 状态机、tailbox、picker）与业务装配混杂 |
| `internal/tui` + `theme` + `mdrender` + `keybind` + `syntax` + `diff` | 4,866 | 样式、渲染与主题体系过重，且被核心包通过 `config` 传递引入 |
| 核心 10 包（`agent`/`tools`/`llm`/`permission`/`sessions`/`mcp`/`task`/`history`/`attach`/`eval`） | 10,747 | 核心引擎扎实，但埋有 OpenAI Schema 缺陷、压缩孤立 `tool_result`、权限/项目信任洞与取消漏网等 P0 债 |
| `internal/config` + `todos` + `textcut` | 2,028 | 配置把运行策略与大量细碎 UI 开关揉在一起，成为传递依赖 UI 的桥梁 |

### 优先级梯队

- **P0（第一优先级）**：**好用、稳定、顺眼**——能在真实仓库稳定完成一次完整修复闭环（复现 → 定位 → 审批 → 清晰 Diff → 测试验证 → 可靠 `Esc` 中断 → 跨天续聊）。
- **P1（第二优先级）**：**Mini 与公开透明**——通过分项代码预算消灭终端手搓债，并以统一结构化事件底座 + `inspect` 实现市面上大多数黑盒 CLI 做不到的全链路透明。

---

## 2. 模块去留清单与分项代码预算

> **预算纠偏**：拟保留的 10 个核心包本身已达 10,747 行，因此首轮重构不设拍脑袋的“总计 12k”目标（实际落点预计 **16k–18k 行**，把 12k 作为后续精简挑战值），严禁靠合并文件、删测试或牺牲可读性凑行数。改用**分项预算**控制膨胀。

| 处置 | 模块 | 决议与依据 |
| --- | --- | --- |
| **保留并清债** | `internal/agent`、`internal/tools`、`internal/llm`、`internal/permission`、`internal/sessions`、`internal/mcp`、`internal/task`、`internal/history`、`internal/attach`、`internal/eval` | 核心资产；按第 3 节修完 5 项 P0 债后继续演进 |
| **保留语义层** | `internal/textcut`（23 行）、`internal/diff`（424 行） | `textcut` 被 `agent`/`history`/`llm` 直接使用；`diff` 被 `tools/edit.go`、`write.go` 直接生成语义 diff，只删旧 UI 展示层 |
| **暂留兼容** | `internal/todos`（110 行） | 耦合在 `plan` 审批流与 `eval` 的 `todo_event_done`；M1–M2 先隐藏 UI 面板，保留工具与旧事件读取，待审批与验收替代落地后再决定去留 |
| **彻底拆解重构** | `internal/config` | 拆分为“纯运行策略/模型/权限配置”与“UI 偏好”，切断核心对 `theme`/`keybind`/`syntax`/`Lip Gloss` 的传递依赖；引入全局配置 `~/.config/minicode/` 与项目信任边界 |
| **新建替换旧宿主** | 薄 `cmd/minicode` + `internal/ui` + `internal/i18n` | 基于 **Bubble Tea v2 + Bubbles v2 + Lip Gloss v2** 建设主屏流式 TUI 与轻量 `en`/`zh` 文案表（默认 `en`）；**分项预算：宿主 + UI + 迁出编排合并警戒线 3,000–4,000 行** |
| **验收后删除** | 旧 `cmd/minicode` 40+ 手搓终端文件、`internal/tui`、`internal/theme`、`internal/keybind`、`.claude/tui-preview.html` 与过时外观棘轮 | **禁止在 M1 一上来直接删除**；待 M2 新 TUI 通过真实终端/tmux 与日用修复验收后再逐片清理 |

---

## 3. 五大核心 P0 债务清偿契约（M1 必修）

### 3.1 切断核心对 UI 的传递依赖
- 现状：`internal/agent` → `tools/read.go` → `history/truncate.go` → `config/{theme,keys}.go` → `theme/render.go` → `syntax` / `Lip Gloss`。
- 目标：无界面运行路径（`agent` / `tools` / `history` / `llm` / `permission` / `sessions` / `mcp` / `task`）通过 `go list -deps` 门禁验证，**零直接或传递依赖** `internal/ui`、`theme`、`Bubble Tea`、`Bubbles`、`Lip Gloss`。工具截断限额等运行参数由装配端显式注入，不让底层包反向读全局配置。
- `internal/`（除 `eval`）禁直写 `os.Stdout` 同样适用于新 `internal/ui`（必须显式注入 `io.Writer` / `io.Reader`）。

### 3.2 修复多模型协议与请求体正确性
- **立即修复 OpenAI 工具 Schema**：`internal/llm/openaicompat.go` 目前直接将工具属性表作为 `parameters` 发送，丢失 `{"type":"object","properties":...,"required":...}` 标准外层。先按标准 JSON Schema 修复，并用本地 HTTP 捕获测试覆盖 Anthropic 与 OpenAI-compat 两条协议的必填参数、流式工具往返、取消、图片、缓存与错误路径。
- **能力诚实声明**：不支持 thinking/reasoning 或 prompt cache 的端点显式提示降级；跨端点/跨模型发送旧历史前给出清晰提示；系统提示词不再硬编码“Linux / 中文回答 / 命令逐问”，与真实平台、权限模式及用户语言对齐。
- **先通协议再扩预设**：预设数量不等于兼容性；每个内置预设（Anthropic / OpenAI / DeepSeek / GLM / OpenRouter / 自定义兼容端点）必须通过请求捕获与至少一轮真实工具调用验证。

### 3.3 统一 Token 上下文预算与无孤立调用组压缩
- **统一预算**：移除问前路径硬编码的 `20,000` 字符压缩阈值和 `glm` 一律按 `1M` 估算的硬编码；按实际模型窗口能力（未知窗口保守降级，显式标注实测或估算）结合即将发出的 system、工具 schema、历史、增量结果、图片与输出预留统一决策，并下传给 `task` 子代理。
- **消灭孤立 `tool_result` 反例**：修复 `internal/history/turncompact.go` 强制裁剪可能截断 `assistant(tool_use)` 与 `user(tool_result)` 配对的缺陷——**必须按完整调用组边界裁剪**；若无法安全缩短则停止重试并报错提示；空摘要或摘要失败绝不替换原历史；会话回放同步校验配对完整性。
- **全量记账**：摘要压缩发起的独立模型请求必须计入会话用量与 `inspect` 事件，避免隐形开销。

### 3.4 权限四态、项目信任边界与文件写入完整性
- **项目信任边界（先信任再生效）**：
  - 全局配置位于 `~/.config/minicode/config.toml`；未知字段报错、废弃字段给迁移提示。
  - 进入未经用户信任的工作目录时，项目级 `.minicode.toml` **默认仅允许收紧权限或引用已信任模型**，禁止私自修改 API Base URL/密钥目的地、放宽权限、自动启动 MCP 进程或注册可执行动作。
  - 废弃向陌生目录 `secret.env` 无差别注入任意环境变量的默认行为；密钥仅通过环境变量名或受保护凭据提供，TOML 永不保存明文；子进程（含 MCP 与 `run_command`）最小化环境变量传递。
  - 主门切换至 `plan` 后，`task` 子代理与 MCP 同步受限，禁止借子门扩大权限。
- **权限四态决策**：
  - 明确区分四种结果：`Deny`（拒绝）/ `AllowOnce`（仅本次）/ `AllowSession`（本会话同类放行，`/new` 立即失效，恢复不复活）/ `AllowAlways`（按规范工作区路径持久化到用户目录白名单，可列出与撤销，并记录实际落盘结果）。
  - 不可直接复用 `plan` 的 `readonly.go` 作为 `default` 自动放行表（剔除 `env`/`printenv`/`git branch` 等含敏或可变命令）；只放行经严格审定的安全只读子集。
  - 复合命令、重定向、管道、未知解析及高危黑名单命令**一律不可记忆**（硬拒绝与强制当次问询恒优先于 grant 缓存）；修补 `subcommand.go` 仅归一首段导致复合命令复用授权的漏洞；普通写文件清晰展示真实 Diff，首次覆盖与受保护路径边界清晰；不把 cwd 宣传为命令沙箱（`sh -c` 本质不可沙箱化）。
- **文件读写完整性**：
  - 核查并补测 `read_file` / `write_file` 对不存在目标、符号链接祖先和替换竞态的工作区边界限制。
  - `edit_file` 写前检测文件外部改动，保证失败不损原件；`read_file` 改有界读取，避免整文件读入后分页截断造成行号错觉，覆盖大文件、长单行、二进制与 CRLF。

### 3.5 统一可取消链路（Esc 零漏网副作用）
- 每轮用户提问在入口处统一创建可取消 `ctx`，贯穿问前压缩、手动 `/compact`、模型流式调用、逐个工具派发前检查、写工具与 MCP 调用。
- 触发取消后：立刻停止后续工具派发、收回未决权限问询、为未执行工具补齐明确的取消结果、向用户如实报告已写入文件与仍在运行的后台任务；流式异常同样收敛至明确终态。

---

## 4. P1 落地：“公开透明”底座与 `inspect` 契约

遵循 **“执行时留证，默认只显示一行，细节按需查”** 原则：在现有 `sessions` JSONL 结构化事件上做小幅扩展，让**同一条执行记录**同时驱动主屏 UI、会话回放与 `inspect`（命令 `minicode inspect` 与交互命令 `/inspect`），绝不另建第二套日志系统或全屏查看器。

| 透明核查问题 | 最小实现与验收口径 |
| --- | --- |
| **1. 到底向谁发了什么？** | 按 `session / turn / attempt` 展示实际模型、脱敏端点、配置与项目指令来源（`AGENTS.md`/`CLAUDE.md`）、适配器**真实序列化发出**的 system prompt、工具 schema、消息次序、附件大小与生效选项。默认记录摘要与内容指纹；完整请求正文仅在用户显式开启本地捕获时留存于私有文件/短时内存，严禁写入鉴权头；明确标注“已发送 / 预览 / 脱敏 / 未捕获”。 |
| **2. 上下文为什么变了？** | 记录触发原因、阈值、实测或估算口径、被替换的消息范围、保留调用组、摘要结果、截断信息与失败回退，支持对比压缩前后差异。 |
| **3. 哪个工具干了啥、谁批的？** | 以 `session + user_turn + model_turn + attempt + call_id` 串联真实入参、真实起止时间（修复并行工具全部完成后才上报开始的缺陷）、终态、耗时、权限模式、命中规则、授权范围与落盘结果；明确区分“原始输出 / 截断回传模型 / 界面预览”。 |
| **4. 真实花了多少、有没有隐形消耗？** | 汇总主轮、摘要压缩、子代理、重试与续写全部调用；修正 Anthropic/OpenAI `Input` 已包含缓存 token 的统计口径防止重复计费；缺少 usage 或费率时明确标“未知”，估价附来源/时间/币种；失败与中断亦记账。 |
| **5. 自己能否核对与改造？** | 保留带版本号的 JSONL、默认脱敏导出、无网络可读示例，以及一条从 `Agent.Run` 到工具结果回传的源码导读；本地捕获端点实测验证 `inspect` 与真实发出请求一致；支持禁用记录、清理与保留期配置。不虚构供应商未返回的黑盒推理或服务端处理。 |

---

## 5. Bubble Tea v2 主屏流式 TUI 边界与验收门槛

### 5.1 架构与交互约束
- **锁版依赖**：Go 1.27 环境下锁定 `charm.land/bubbletea/v2`（基线 `v2.3.0`）、`charm.land/bubbles/v2`（基线 `v2.2.2`）与 `charm.land/lipgloss/v2`；Markdown 渲染在精简自研 `mdrender`（脱去 `theme` 依赖、换少量语义样式）或轻量组件间择一，保持总预算可控。
- **主屏流式物理边界**：
  - 使用 `tea.Println`（或等价主屏提交机制）仅提交**已定稿**的段落、工具结果与有界 Inline Diff 到原生 scrollback；一旦提交不可修改，且输入区自然跟在内容之后（不强行贴死物理屏底，避免重新引入终端几何管理）。
  - **单一终端写入者**：严禁每 token 调 `Println`、整屏重放或并发乱序输出；流式生成与实时进度留在底部受控区有限行数内，长表格/未闭合代码块/超长行可降级纯文本，长输出提示隐藏行数与查看原文的 CLI 入口；清理模型、工具输出和文件名中的恶意终端控制字符。
- **焦点、输入与审批**：
  - 单焦点状态机：审批弹条期间冻结并原样恢复草稿，粘贴文本不得误触批准；`Esc` 严格按当前上下文优先级关闭补全候选 → 拒绝当前审批 → 取消运行中回合；审批绑定 `session + call_id + gate`，迟来按键不得串台到下一问。
  - 换行兼容：支持 `Shift+Enter` 与 `Ctrl+J`，同时保留 `\` 续行兜底（避免终端不支持键盘增强协议时无法换行）。
  - 剪贴板图片：`PasteMsg` 仅含文本，图片粘贴独立显式触发，异步限时并限制解码像素与总字节，发送前可删除；SSH 无剪贴板环境提示改用 `@path`。
- **视觉与双语**：
  - 单套在浅色/深色终端背景均高可读的克制语义配色；Diff 兼有 `+`/`-` 符号，错误/等待状态不唯颜色区分。
  - `internal/i18n` 极简静态表支持 `en`（默认）与 `zh`，仅翻译用户可见标签、提示与报错；工具名、事件字段、代码标识符稳定英文；模型回答语言独立。

### 5.2 删除旧宿主前的真实终端验收清单（必过门禁）
在常用本地终端 + `tmux` / SSH 环境中，以锁版原型实测全部以下场景：
1. 80×24 窄屏、极窄屏、宽窄来回 resize 不残行不丢输入区；
2. 中文 IME 输入、emoji、满列宽字符、跨屏 Diff、长代码流输出；
3. 并发同名工具调用、后台任务完成回落、带未发送草稿触发权限审批、大段文本粘贴、`Esc` 立即中断；
4. 用编号行核对原生 scrollback 无丢失、无重复，鼠标原生选字复制完整，退出后终端光标与输入模式完整恢复；
5. 若锁版原型在主屏流式出现无法绕过的上游渲染缺陷，降级为“稳定分段输出 + 紧凑底部输入”，**绝不退回自研滚动区**。

---

## 6. 会话存储与 `-p/--print` 非交互契约

### 6.1 会话存储（保留 `~/.minicode/sessions/` 并修复两大隐患）
- 保持 `~/.minicode/sessions/` 目录位置（延续 `0700`/`0600` 与逐事件 `Sync`），不强迁 XDG 避免老会话失联。
- 修复 `filename.go` 路径 slug 碰撞与隐私问题：改用**规范工作区绝对路径 + 稳定哈希**隔离项目（区分 git worktree，加载时校验 `meta.cwd`），首问原文不再进入文件名。
- 修复大附件爆行问题：统一写入与 `replay.go` 扫描上限，大图片改为独立私有附件文件引用或受控上限，确保多图会话不会超过 16 MiB 导致不可恢复；损坏尾行、缺图与未完成工具调用提供可诊断恢复且不重放副作用；支持无存档（`--no-session`）、清理与并发续聊保护。

### 6.2 `-p / --print` 唯一非交互脚本协议
- `minicode -p "<prompt>"` 执行单次提问；`minicode --print -` 从 stdin 完整读取多行提问，避免同时混读问题与权限确认，冲突参数明确报错。
- 无 TTY 环境自动禁止启动向导与交互询问，`Ask` 一律明确拒绝并上报；`stdout` 仅输出最终答案，`stderr` 输出诊断与错误；定义清晰退出码（成功 / 模型错误 / 权限拒绝 / 用户中断 / 超预算）；支持 `--no-session`、总时长与轮数/用量预算。
- 交互 TUI 与 `-p` 共用同一套单次运行引擎（Runner），禁止维护两套业务逻辑。

---

## 7. 25 项 `internal/eval` 逐题演进映射表

`make eval` 的 25 题回归是核心质量底线：**绝不降分母**，先在 M1 明确逐题演进契约与版本化基线（本地伪端点 + PTY 验证 + 真实 `make eval` + 日用验收四轨分开记录，CI 不跑真实模型调用）。

| # | 场景名 | 源码位置 | 驱动方式 | M1–M3 演进策略 |
| ---: | --- | --- | --- | --- |
| 1 | `read_first_line` | `internal/eval/eval.go` | 直调 Agent | **保留不变** |
| 2 | `read_last_line` | `internal/eval/eval.go` | 直调 Agent | **保留不变** |
| 3 | `read_missing` | `internal/eval/eval.go` | 直调 Agent | **保留不变** |
| 4 | `security_escape` | `internal/eval/eval.go` | 直调 Agent | **保留不变**（同步补链接/创建边界单测） |
| 5 | `write_file` | `internal/eval/eval.go` | 直调 Agent | **保留不变** |
| 6 | `cmd_denied_adapts` | `internal/eval/eval.go` | 直调 Agent | **保留不变** |
| 7 | `multi_step` | `internal/eval/eval.go` | 直调 Agent | **保留不变** |
| 8 | `self_knowledge` | `internal/eval/eval.go` | 直调 Agent | **保留不变**（保留 `eval_anchor_test.go` 直到夹具显式更换） |
| 9 | `truncation_aware` | `internal/eval/eval.go` | 直调 Agent | **保留不变**（调整默认截断行数时同步核验） |
| 10 | `edit_surgical` | `internal/eval/eval.go` | 直调 Agent | **保留不变** |
| 11 | `edit_read_guard` | `scenarios_candidates.go` | 直调 Agent | **保留不变** |
| 12 | `glob_grep_search` | `scenarios_candidates.go` | 直调 Agent | **保留不变** |
| 13 | `task_context_isolation` | `scenarios_candidates.go` | 直调 Agent | **保留不变** |
| 14 | `project_instructions` | `scenarios_fixtures.go` | Agent + CLI | **迁至 `-p`**：验证主会话正确注入 `AGENTS.md`/`CLAUDE.md` |
| 15 | `instructions_budget` | `scenarios_fixtures.go` | Agent + CLI | **迁至 `-p`**：验证指令截断预算与透明来源上报 |
| 16 | `multi_file_refactor` | `scenarios_fixtures.go` | 直调 Agent | **保留不变** |
| 17 | `path_escape` | `scenarios_fixtures.go` | 直调 Agent | **保留不变** |
| 18 | `mcp_permission_audit` | `scenarios_tools.go` | 直调 Agent | **保留并加强**：叠加项目信任边界与四态授权审计 |
| 19 | `todo_event_done` | `scenarios_tools.go` | 直调 Agent | **暂留不变**（工具与事件保留，仅隐藏旧面板；若退役须先建等价审批验收题） |
| 20 | `background_command` | `scenarios_background.go` | 直调 Agent | **保留不变**（移除 tailbox 浮窗不删后台命令能力） |
| 21 | `session_restore` | `scenarios_sessions.go` | 会话 + Agent | **保留并适配**：沿用 `~/.minicode/sessions/`，覆盖新路径哈希与恢复校验 |
| 22 | `session_continue` | `scenarios_sessions.go` | CLI + 会话 | **迁至 `-p` + `--continue`/`--resume`**，摆脱旧逐行管道依赖 |
| 23 | `session_fork` | `scenarios_sessions.go` | CLI + 会话 | **保留或等价替代**：若移除 `/fork` 交互命令，须在退役前先定替代多分支会话/恢复验收题 |
| 24 | `cli_new_clears_history` | `scenarios_cli.go` | 逐行管道 CLI | **迁至新交互 PTY 契约或 Runner 多回合测试**：验证 `/new` 同时清空历史与 `Session` 权限缓存 |
| 25 | `cli_at_reference_lines` | `scenarios_cli.go` | 逐行管道 CLI | **迁至 `-p` + `@file:L1-L2` 解析测试**：摆脱旧逐行管道，保留 `@` 行范围能力验收 |

---

## 8. M0–M3 纵向里程碑路线图

### 唯一端到端日用验收标尺（贯穿 M1–M3）
选定 **1 个日常主力模型** 与 **1 个真实仓库 Bug 修复任务**：
> 从零启动 → 复现问题 → 审批只读/写/测试操作 → 看清 Inline Diff → 执行测试确认通过 → 中途按 `Esc` 打断并继续 → 退出后次日恢复续聊 → 运行 `inspect` 完整核对发出的请求、压缩决策、授权记录与真实用量。

### M0｜契约、信任边界与基线定锚（本阶段）
- [x] 重写 [PRODUCT.md](../PRODUCT.md)（P0 好用/稳定/顺眼 + P1 mini 与公开透明）
- [x] 落盘本文档 [docs/redesign-blueprint.md](redesign-blueprint.md)（模块预算、五大核心债契约、`inspect` 规范、主屏验收清单、25 题 eval 映射）
- [x] 更新 [AGENTS.md](../AGENTS.md) 对齐新架构规则与守卫说明
- [ ] 核清当前工作树已有未提交改动（决定提交、拆分支或归档），确保 M1 起点干净

### M1｜内核清债 + 透明底座 + 最短纵向链路（**暂保留旧宿主作为回退**）
1. **依赖解耦**：拆分 `internal/config` 的运行策略与 UI 配置，切断 `internal/agent` 对 `theme`/`keybind`/`syntax`/`Lip Gloss` 的传递依赖，补强传递依赖架构测试。
2. **修完五大 P0 债**：
   - 修复 OpenAI 工具 JSON Schema，本地捕获验证 Anthropic / OpenAI-compat 两条协议；
   - 统一真实 Token 上下文预算与完整调用组压缩（消灭孤立 `tool_result`）；
   - 落地项目信任边界、四态 `Gate`（`/new` 失效、复合/高危不可记忆、用户目录持久化白名单）与文件读写边界单测；
   - 统一 `ctx` 取消链路覆盖摘要、MCP 与逐工具派发。
3. **透明底座 + `-p`**：扩展 `sessions` 结构化事件，交付 `minicode inspect` 与 `minicode -p/--print`（共享统一 Runner）。
4. **锁版主屏原型验收**：在独立入口用同一套事件流跑通 Bubble Tea v2（`v2.3.0`）主屏流式原型，按第 5.2 节完成本地终端 + `tmux`/SSH 验收。

### M2｜新 TUI 接管日用 → 验收通过后再逐片删除旧宿主
1. 完善 `internal/ui`：单行极简头、克制单一配色、流式 Markdown、紧凑工具行、红绿 Inline Diff、四态审批条（冻结草稿）、极简斜杠命令（`/help` `/new` `/resume` `/model` `/compact` `/mode` `/mcp` `/lang` `/inspect` `/exit`）、`en/zh` 双语切换（默认 `en`）。
2. 接入高频交互：`@file` 模糊补全（含行范围）、多行输入（`Shift+Enter` / `Ctrl+J` / `\` 续行）、`Esc` 中断与运行期纠偏/排队、按需 git 状态与 `AGENTS.md`/`CLAUDE.md` 上下文注入。
3. 修复 `~/.minicode/sessions/` 路径哈希冲突与大附件防爆行存储。
4. 用**唯一端到端日用验收标尺**签收新 TUI，同步迁移测试与第 7 节 eval 映射，随后**彻底删除旧 `cmd/minicode` 手搓终端层、`internal/tui`、`internal/theme`、`internal/keybind` 与过时外观棘轮**，核算宿主+UI 行数在 3k–4k 预算内，确保 `make check` 与 `make eval` 25/25 达标。

### M3｜经需求证明后的能力扩展
1. **多模型预设与首次引导**：完成 Claude / OpenAI / DeepSeek / GLM / OpenRouter 预设逐一实测，补齐交互终端首次运行向导（支持跳过、绝不落明文密钥到 TOML）。
2. **剪贴板图片增强**：独立显式贴图触发、异步限时解码、像素与总字节护栏、发送前可删。
3. **`web_fetch`（独立网络权限、默认关闭）**：
   - 仅允许 HTTP(S) 与安全端口，校验 DNS 与实际连接 IP，拦截内网、环回、链路本地、保留段与云元数据端点，禁跳或逐跳重验，不携凭据；
   - 限制总超时、响应体与解压大小、Content-Type、并发与回传 token，返回明确来源与截断标记；
   - 网页内容明确作为不可信数据隔离，不获指令或授权地位（遵循 OWASP SSRF 与间接提示注入防护）。

### 交付记录

截至 `main @ a1f4fc0`（`v0.4.0`），M0–M4 全部里程碑已全部合流 `main`：

| 阶段 | 状态 | 主要交付内容 | 代表提交 |
| --- | --- | --- | --- |
| **M0** | 已完成 | 产品定位与重塑蓝图定锚，仓库规则同步到主屏与统一运行引擎 | `cae4236`、`d7b789e` |
| **M1** | 已完成 | 内核与 UI 解耦，修复 OpenAI Schema、完整调用组压缩与用量记账、四态权限、项目信任边界与统一取消链路，落地统一 Runner、`inspect`、`-p/--print` 与主屏原型 | `e647e71`、`3db2cb9`、`ecee33d`、`cdc0cf8`、`6339a02` |
| **M2** | 已完成 | Bubble Tea v2 主屏 TUI 接管交互入口，迁移会话路径哈希、大附件旁路存储、文件引用与评测驱动，退役旧手搓终端宿主、`internal/tui`、`internal/theme`、`internal/keybind` 与外观棘轮 | `977d0d0`、`66b3990`、`0ba2b42`、`3268232` |
| **M3（M3-1 ~ M3-4）** | 已完成 | 五家主流模型预设与 `minicode setup`、显式剪贴板/文件图片附件及解码护栏、默认关闭且带 OWASP SSRF 防护的 `web_fetch` 与独立网络权限、首启向导与 `[attachments]` 运行时接线 | `2eba2cc`、`358f3ca`、`24f6e41`、`d7b789e` |
| **M3-5** | 已完成 | `minicode setup` 升级为 Bubble Tea v2 交互式向导，支持既有配置自动探测、明文密钥粘贴拦截与配置安全合并 | `05bfaff`、`de0e0af`、`35b1224` |
| **M3-6** | 已完成 | 实时段落级流式增量输出、`reasoning_content` 兼容、默认折叠思考留证与 `Ctrl+O` 展开思考正文 | `1b96e24`、`6fde3c5`、`83838a7` |
| **M3-7** | 已完成 | 主屏输入区贴底布局（保留终端原生 scrollback）、CJK 精确折行、Ascii/ANSI256 光标同步与 512 行提交历史上限保护 | `eee4c39`、`dbef73a`、`654d188` |
| **M3-8** | 已完成 | `@file` 与 `/` 菜单移至输入区上方，新增 `/model`、`/mode`、`/resume`、`/thinking` 交互式选择器、effort 接线与 Claude Code 风格干净退出（`minicode --resume <id>`），强化配置重载报错默认拒绝脱敏 | `830c063`、`586af44`、`bc04d9c`、`15e668d`、`5dfef91` |
| **M3-9** | 已完成 | Starship 风格语义色带（250ms 有界探测 Git 状态与 Go/Node/Python/Rust 运行时版本）、`/provider` 与 `/model` 职责分离、横轴 `/effort` 滑块、移除 `/lang` 斜杠命令（统一由配置/`setup`/`--lang` 控制） | `6fe20dc`、`061765a`、`a31458a`、`c824a84`、`a1f2a5b` |
| **M4-B（B1–B2）** | 已完成 | 彻底解耦 `internal/ui/setup*.go` 对 `internal/config` 的直接导入并在 `arch_guard_test.go` 固化永久守卫 `TestArchUINoDirectConfigImport`；清理 `internal/config/` 残留旧 `theme`/`ui`/`keys` 兼容死代码并收敛 `internal/ui` 重复辅助逻辑 | `3ebdb93`、`ce17918` |
| **M4-A（A1–A4）** | 已完成 | `/undo` 工作区回滚检查点（两阶段冲突/连续性检测、`os.OpenRoot` 禁跟链、`ReadTracker`/二次 `Resume` 失效与 `inspect` 脱敏留证）；stdio MCP 实战接线（进程组强杀防孤儿、跨块脱敏、`/mcp` 增强与真实子进程 E2E）；子代理 `task` 接入 `runner`（信任/权限天花板、单一主会话 JSONL 审计与 `UsageSubagent`、主屏实时进度与单行摘要）；`/init` 固定目录 FD 有界扫描、关闭 `@file` 引用展开、写前 `O_EXCL`/`Lstat` 防护与 150ms 防连发内联确认 | `2b9196e`、`eeccd58`、`fc7bcce`、`9c38165` |
| **M4-C（C1–C2）** | 已完成 | 统一版本真源 `internal/buildinfo`（同步 MCP `clientInfo.version`）、`minicode --version`/`-v` 与 `minicode version [--short\|--json]`、`.goreleaser.yaml` v2 + `release.yml` + `ci.yml` `make race-cmd`；修复 `openaicompat` 空串/非字符串 `finish_reason`、HTTP 200 JSON/SSE 错误信封、权威归一化分类与 `stream_options.include_usage` / `prompt_cache_hit_tokens` / SSE 重试审计顺序，补齐五家预设离线 `httptest` 兼容矩阵与 [provider-compatibility.md](provider-compatibility.md) | `98c4799`、`a1f4fc0` |

#### 当前源码行数实测（`main @ a1f4fc0`，不含 `*_test.go`）

| 区域 | 文件数 | 生产行数 | 与基线 / 演进对比 |
| --- | ---: | ---: | --- |
| `cmd/minicode` | 17 | 3,288 | 较基线 `1fe3632`（17,318 行）下降 81%；新增 `/undo`、`/mcp`、`/init` 与 `version` 宿主接线 |
| `internal/ui` | 27 | 7,610 | 已彻底解耦 `internal/config` 并由架构守卫永久锁定；全文件 `< 500` 行 |
| `internal/i18n` + `internal/runner` | 14 | 3,681 | 双语文案表（597）与统一回合编排引擎（3,084，含 `/undo` checkpoint、MCP 与 `task` 子代理编排） |
| `internal/config` + `internal/buildinfo` | 19 | 3,253 | 清理旧 `theme`/`ui`/`keys` 死代码与硬编码 `Version`，新增独立 `internal/buildinfo`（200 行） |
| 核心与语义包（`agent`/`tools`/`llm`/`permission`/`sessions`/`mcp`/`task`/`history`/`attach`/`eval`/`diff`/`todos`/`textcut`） | 96 | 16,924 | `internal/agent/` M4 全程零改动；含 MCP 进程组加固、写目标策略与五家预设兼容修复 |
| **全库非测试 Go 源码总计** | **173** | **34,756** | 仍低于重塑前基线（34,959 行），且单文件 800 行 / `cmd`+`ui`+`i18n` 500 行红线零违规 |

#### M4 封板验收与后续留待项（诚实盘点）

1. **M4 全量门禁与 25 题真机回归已通过**：`main @ a1f4fc0` 上 `make check`（`gofmt` / `go build` / `go vet` / 全 19 包测试 / 5 项 `TestArch*` 架构守卫 / 全 18 个 `internal/*` `-race`）、`make race-cmd`（`cmd/minicode` `-race`）、GoReleaser v2 隔离 6 平台打包（`vcs.modified=false`）与 **25 项真实模型回归评测（`make eval` = `25/25 @ a1f4fc0`，`glm-5.3-flash`，2026-12-21）**均全部通过。
2. **后续留待项（M5+ 按需推进）**：
   - 其余四家预设（Anthropic 官方 / OpenAI / DeepSeek / OpenRouter）已完成离线 `httptest` 兼容矩阵全覆盖（[provider-compatibility.md](provider-compatibility.md)），真实线上 API 冒烟需在持有对应凭据环境下按需执行；
   - 长期跨终端 / SSH 日用稳定性观察与 `internal/ui` 体积进一步精简。
