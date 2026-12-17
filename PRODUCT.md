# Product

<!-- impeccable:product-schema 1 -->

## Platform

minicode 是用 Go 单模块实现的终端编程助手。交互态基于成熟 TUI 底座（Bubble Tea v2 + Lip Gloss）提供**主屏流式滚动**体验，尊重终端原生滚动回看与选字复制；非交互态通过 `minicode -p` / `--print` 服务脚本调用与回归评测。

## Users

- **日常重度自用的开发者**（首要是维护者 river 在自己的真实仓库里持续使用）：需要一款启动无阻力、界面耐看、交互顺手、能可靠完成真实修复任务的终端编程助手。
- **反感黑盒、希望掌控工具的工程师**：既想看清每一轮模型调用到底发出了什么、上下文为何被裁剪、哪个工具被谁批准、花了多少 token，也希望在需要时能读懂核心源码并按需扩展。

## Product Purpose

打造一款**日常真能自用的轻量终端编码助手**，并严格按以下优先级取舍：

1. **P0（第一优先级）：好用、稳定、顺眼。** 核心交付标准是一次完整的真实修复闭环——用户能在真实项目里复现问题、看清并批准操作、查看清晰的 Inline Diff、运行测试验证、按 `Esc` 随时可靠中断、第二天恢复续聊，全程无闪烁错位、不打断心流。
2. **P1（第二优先级）：Mini 与公开透明。** 在满足 P0 的前提下控制工程体量（不自造终端引擎、执行分项代码预算），并把**公开透明**做成核心产品力：市面上大多数编程 CLI 是黑盒，minicode 做到**执行时留证、默认只显示一行、细节随时可查**（`inspect`），同时保持从 `Agent.Run` 到工具回传的核心链路清晰可读。

## Non-Goals（明确不做）

- 不自研终端引擎：不再手搓 raw mode、光标几何计算、altscreen 历史查看器、自研滚动与搜索框。
- 不做全屏多栏桌面化 IDE 界面：坚持主屏流式输出，保留终端原生滚动与复制体验。
- 不背历史包袱：废弃旧的双轨 `plain` 逐字节契约、复杂多主题引擎（如 `eclipse` 卡片/大横幅）、键位重绑定与后台命令悬浮 tailbox。
- 不污染业务仓库：会话与状态保存在用户目录，不要求每个项目维护独立模型配置。

## Positioning

- **借成熟底座保“真 Mini”。** 把终端输入、布局与样式交给 Bubble Tea v2 / Bubbles v2 / Lip Gloss，消灭上万行脆弱的手搓终端宿主代码，让每一行自研代码都花在 Agent 内核、透明可观测与真实编码体验上。
- **公开透明贯穿运行期与源码。** 同一条结构化事件记录同时支撑 UI 展示、会话回放与 `inspect` 核查：用户随时可以核对实际发往模型端点的请求体、系统提示词与指令来源、上下文压缩原因、工具真实入参/截断回传与权限命中规则，以及含主轮/压缩/重试/子代理在内的真实用量统计。
- **开箱顺手，先信任再放行。** 全局用户配置 `~/.config/minicode/` 配合主流模型商预设与首次引导（仅交互终端触发），一次配置即可在所有仓库开用；但进入陌生仓库时，项目级配置默认只能收紧权限，禁止未经信任私自改写模型端点、放宽权限或自启 MCP 服务。

## Operating Context

- 单用户在任意目标仓库目录启动 `minicode`（`MINI_AGENT_DIR` 可覆盖工作目录）。
- 全局配置位于 `~/.config/minicode/`；全局会话日志位于 `~/.minicode/sessions/`（按规范工作区路径 + 哈希隔离，权限 `0700`/`0600`，逐事件同步落盘，大附件避免撑爆单行 JSONL）。
- 凭据通过环境变量名或受保护凭据机制提供，配置文件（TOML）不保存明文密钥，且子进程仅获传必需变量。
- UI 支持 `en` / `zh` 双语切换（默认 `en`），通过 `~/.config/minicode/config.toml`、`minicode setup` 或 CLI `--lang` 选择 `en`/`zh`；代码标识符、工具名、事件字段名保持稳定英文，模型回答语言独立由用户对话决定。

## Capabilities and Constraints

- **视觉与交互**：现代极简、高信息密度（对标 Claude Code / Codex CLI），主屏贴底输入区与 Starship 风格语义色带（自动探测 Git 状态与 Go/Node/Python/Rust 运行时版本），克制单一语义配色（浅深终端背景均可读、状态不唯颜色区分），重心放在 Markdown 正文、紧凑工具摘要与红绿 Inline Diff。保留高频交互：极简斜杠命令（`/help` `/new` `/resume` `/model` `/provider` `/effort` `/compact` `/mode` `/mcp` `/thinking` `/inspect` `/attach` `/paste` `/exit` + 项目自定义命令）、输入区上方交互式选择器与横轴 `/effort` 滑块、`@file` 模糊引用、多行输入（`Shift+Enter` / `Ctrl+J` / `\` 续行）与显式图片附件（`Ctrl+V` / `Alt+V` / `/paste` / `/attach`）、`Ctrl+O` 展开思考正文、`Esc` 可靠中断与运行期排队。
- **核心工具与能力**：读写、精确编辑（带读前置、清晰报错与外部改动检测）、搜索（`glob` / `grep`）、命令执行、子代理（`task`）与 stdio MCP；统一基于模型真实上下文窗口的动态 Token 压缩（按完整 tool_call/tool_result 配对裁剪）；自动按需注入 git 状态与项目指令（`AGENTS.md` / `CLAUDE.md`）。`web_fetch` 作为独立网络权限后置交付、默认关闭，并带 SSRF 与间接提示注入防护。
- **权限四档与四态决策**：保留 `default` / `work` / `plan` / `yolo`（通过 `--mode` 或 `/mode` 切换）与高危黑名单。`default` 档自动放行工作区只读文件与经过严格核验的安全只读命令；需确认操作提供显式四态：**拒绝 / 允许本次 / 本会话同类放行（`/new` 即失效）/ 持久白名单（按项目存于用户目录、可列出与撤销）**；复合命令、重定向与高危命令一律不可记忆。
- **多模型协议**：支持 `anthropic` 与 `openai-compat` 两种协议，先以本地请求捕获与严格 Schema 校验保证协议正确性，再逐一验证 Claude、OpenAI、DeepSeek、GLM、OpenRouter 等主流预设。

## Product Principles

1. **真实修复闭环是唯一验收标尺。** 任何改动都以“能否在真实项目完成复现 → 修改 → Diff 审阅 → 测试验证 → 中断恢复”为准，不以花哨外观或纸面功能计数自欺。
2. **公开透明，执行即留证。** 不对用户隐藏系统提示词、上下文裁剪、隐形模型调用或真实消耗；所有展示与 `inspect` 核查源自同一条真实执行记录。
3. **架构精干、依赖单向。** 核心包（`agent` / `tools` / `llm` / `permission` / `sessions` / `history`）绝对不直接或传递依赖任何 UI / 主题 / Lip Gloss / Bubble Tea 包；`internal/` 禁直写 `os.Stdout`。
4. **安全与项目信任先于便利。** 文件工具严格圈定工作区（校验符号链接与创建竞态），命令执行不假称沙箱；未知项目配置不可越权外发密钥、放宽权限或静默起进程。
5. **尊重终端原生能力，克制即耐看。** 顺应主屏流式滚动与原生选字复制，在真实终端与 `tmux`/SSH 下以稳定性和可读性为先。

## Evidence on Hand

- 完整的重塑架构、删减清单、分项代码预算、25 项评测映射与 M0–M3 里程碑见 [docs/redesign-blueprint.md](docs/redesign-blueprint.md)。
- 仓库开发与架构护栏约定见 [AGENTS.md](AGENTS.md)；CI 检查见 [.github/workflows/ci.yml](.github/workflows/ci.yml)。
