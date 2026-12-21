# CLI 使用参考

首次安装和任务示例见 [README](../README.md)。本页中的项目配置、指令文件和自定义命令都以 minicode 的工作目录为基准。

## 启动与子命令

在目标项目目录运行 `minicode`。默认工作目录是启动时所在的目录，可用环境变量 `MINI_AGENT_DIR` 覆盖。Go 安装的二进制位于 `GOBIN`，未设置时通常为 `$(go env GOPATH)/bin`。

### 常用子命令

| 操作 | 命令 |
| --- | --- |
| 启动交互式主屏 TUI（要求 TTY） | `minicode` |
| 非交互单次提问（脚本 / 管道） | `minicode -p "问题"` 或 `cat task.txt \| minicode --print -` |
| 运行交互式配置向导 | `minicode setup` |
| 信任 / 查看 / 取消信任项目目录 | `minicode trust [path]`、`minicode trust --list`、`minicode untrust [path]` |
| 核查会话请求、压缩、授权与用量 | `minicode inspect [session-id]`（默认当前项目最近会话，支持 `--latest`、`--turn N`、`--json`、`--export <file>`） |
| 列出当前项目历史会话 | `minicode sessions` |
| 查看最近 N 天用量汇总 | `minicode stats --days 7`（默认 30 天） |
| 运行 25 项模型评测套件 | `minicode eval`（或源码目录 `make eval`） |
| 查看构建版本、提交与平台信息 | `minicode version`（支持 `--short`、`--json`）或 `minicode --version` / `-v` |

### 常用启动参数

| 参数 | 说明 |
| --- | --- |
| `-p, --print <prompt>` | 非交互执行单次提问；传 `-` 表示从 stdin 完整读取多行提问。最终回答输出到 stdout，诊断输出到 stderr，与 `--lang` 互斥 |
| `--mode <mode>` | 初始权限档位：`default`（默认）、`work`、`plan`、`yolo` |
| `--model <id\|alias>` | 指定模型 ID 或已配置的 provider 别名 |
| `-r, --resume <id>` | 恢复指定会话（支持完整 ID 或唯一前缀，与 `-c`、`--no-session` 互斥） |
| `-c, --continue` | 续聊当前项目最近一次会话（与 `--resume`、`--no-session` 互斥） |
| `--no-session` | 不写入会话日志与请求捕获文件 |
| `--max-turns <n>` | 限制每次提问的模型轮数上限（`0` 表示不限） |
| `--timeout <duration>` | `--print` 模式总超时（如 `30s`，`0` 表示不限；仅限 `--print`） |
| `--lang <en\|zh>` | 交互界面语言，默认读取 `config.toml` 的 `language` 或回落 `en` |
| `-v, --version` | 输出构建版本、提交、时间、Go 版本与平台信息后退出（无需 TTY 或配置） |

`--print` 退出码约定：`0` 成功、`1` 运行/模型错误、`2` 参数或用法错误、`3` 权限拒绝、`4` 超过轮数或时间预算、`130` 用户中断。无 TTY 启动交互模式会以退出码 `2` 提示改用 `-p/--print`。

## 配置模型

全局配置文件位于 `~/.config/minicode/config.toml`（可用 `MINICODE_CONFIG` 覆盖路径）。推荐通过 `minicode setup` 生成或更新配置。

- **内置预设**：`anthropic`、`openai`、`deepseek`、`glm`、`openrouter`，以及自定义模板 `custom-openai`、`custom-anthropic`。各预设的协议差异、流式推理、缓存口径与重试矩阵见 [多模型供应商兼容矩阵](provider-compatibility.md)。
- **凭据安全**：TOML 只保存环境变量名（`api_key_env`、`base_url_env`），不保存明文密钥。Anthropic 协议默认读取 `ANTHROPIC_API_KEY` 或 `ANTHROPIC_AUTH_TOKEN`。
- **严格校验**：未知字段或非法取值会点名报错，绝不静默忽略。旧版 REPL 配置项 `theme`、`[themes]`、`[ui]`、`[keys]` 已彻底移除，出现在全局或项目配置中均会按未知字段拒绝。

### 全局配置示例

```toml
default_provider = "team"
language = "zh"          # en（默认）或 zh
effort = "medium"        # off | low | medium | high | xhigh | max
private_capture = false  # true 时将完整请求正文写入受保护私有捕获文件，绝不记录鉴权头

[provider.team]
protocol = "openai-compat"             # anthropic 或 openai-compat
base_url = "https://api.example.com/v1" # 固定端点，或改用 base_url_env = "TEAM_MODEL_URL"
api_key_env = "TEAM_MODEL_KEY"         # 留空表示允许匿名访问（如本地服务）
model = "your-default-model"
models = ["your-default-model", "your-fast-model"]
```

接入 `openai-compat` 服务时，URL 应包含服务要求的路径前缀（例如 `/v1`），适配器会在其后追加 `/chat/completions`。若某个 `[provider.<name>]` 同时填写了 `models` 列表，`/model` 选择器会按该列表展示当前供应商下的可选模型。顶层 `model` 可覆盖默认模型 ID；CLI `--model` 优先级最高。

### 项目信任边界

项目根目录可放置可选的 `.minicode.toml` 覆盖配置（仅存在旧名 `.mini-agent.toml` 时仍兼容读取并提示改名）：

- **未信任项目（默认）**：仅允许收紧权限（如切至 `plan`、追加 `deny_commands` / `protect_paths` / `web_fetch.deny_hosts`）或选择已信任的全局配置；**忽略**项目私自声明的 API 端点、放宽权限、开启 `web_fetch` 或启动 MCP 服务，并在 stderr 给出提示。
- **已信任项目**：在项目目录运行 `minicode trust`（或 `minicode trust <path>`）后，允许 `.minicode.toml` 提供完整配置覆盖。随时可用 `minicode trust --list` 查看、用 `minicode untrust [path]` 撤销。信任列表按规范路径保存在用户配置目录，不污染业务仓库。

## 交互界面与斜杠命令

交互模式基于 Bubble Tea v2 运行在终端主屏：

- **贴底输入区与原生回滚**：底部固定输入与状态区，已定稿的回答、工具摘要与红绿行内 Diff 写入终端原生 scrollback，支持原生滚轮回看与选字复制。
- **Starship 风格语义色带**：启动时以严格有界预算（250ms）自动探测工作区路径、Git 状态（分支、脏标记、领先/落后上游）与 Go / Node / Python / Rust 运行时版本。
- **输入框上方选择器**：输入 `@` 模糊检索工作区文件（支持 `@path:L1-L2` 行范围），输入 `/` 展示对齐命令菜单；`/model`、`/provider`、`/mode`、`/resume`、`/thinking` 与 `/init`（既有 `AGENTS.md` 确认）在输入区上方弹出交互式选择器；`/effort` 打开横轴滑块。
- **干净退出**：通过 `/exit`、`/quit`、空行 `Ctrl+D` 或空闲 `Ctrl+C` 退出时，自动擦除底部输入区；若本场产生过对话，仅在终端留下紧凑的 `minicode --resume <id>` 提示。

### 斜杠命令全表

| 命令 | 用途 |
| --- | --- |
| `/help` | 显示内置斜杠命令与项目自定义命令清单 |
| `/new`、`/clear` | 开启新会话，同时清空对话历史、本会话临时授权缓存与暂存附件 |
| `/resume [id]` | 无参数时打开会话选择器；带参数时恢复指定会话 ID 或前缀 |
| `/model [id]` | 无参数时打开**当前活跃供应商**的模型选择器（末尾附「切换供应商…」快捷项）；带参数时切换当前供应商下的模型 |
| `/provider [name]` | 无参数时打开供应商选择器（标明协议、默认模型与密钥就绪状态）；带参数时热切供应商（缺密钥时拒绝并提示所需环境变量或 `minicode setup`） |
| `/effort [level]` | 无参数时打开横轴滑块；带参数时直接设置思考强度：`off`、`low`、`medium`、`high`、`xhigh`、`max` |
| `/compact` | 手动将当前对话历史压缩为摘要（按完整工具调用组边界裁剪） |
| `/mode [mode]` | 无参数时打开权限档位选择器；带参数时切换 `default`、`work`、`plan`、`yolo` |
| `/mcp [reconnect [name]\|stop <name\|all>]` | 查看 MCP 服务状态、工具摘要与诊断，或执行重连刷新与停止 |
| `/thinking [on\|off]` | 无参数时打开思考展示选择器；`on` 自动展开后续思考正文，`off` 默认折叠为单行留证 |
| `/inspect [args]` | 在当前会话内查看最近回合的模型请求、压缩、工具授权与用量核查摘要 |
| `/undo` | 回滚上一轮 `write_file` / `edit_file` 对工作区文件的修改（先校验冲突再原子恢复，自动记录审计） |
| `/init [update\|overwrite]` | 有界只读扫描当前工作区并生成或更新 `AGENTS.md`；已存在且未传参时弹出增量更新 / 重新生成 / 取消确认，写入遵循当前权限档位与 `protect_paths` 规则（`plan` 档拒绝写入） |
| `/attach <path\|list\|rm n\|clear>` | 附加工作区内图片文件、查看已暂存附件、按编号移除或全部清空 |
| `/paste` | 异步读取系统剪贴板中的图片并暂存为待发送附件 |
| `/exit`、`/quit` | 干净退出交互会话 |

> **界面语言切换**：UI 语言不再通过斜杠命令在会话中热切，请通过 `~/.config/minicode/config.toml` 的 `language = "zh"` / `"en"`、`minicode setup` 或启动参数 `minicode --lang zh` 设置。

### 快捷键

| 按键 | 作用 |
| --- | --- |
| `Enter` | 提交输入；在选择器/滑块/审批条中确认当前选项；输入末尾为 `\` 时插入续行；模型运行中按 `Enter` 可将 1 条后续消息排队 |
| `Shift+Enter` / `Ctrl+J` | 插入换行（终端不支持键盘增强协议时，也可用行尾 `\` 续行） |
| `@` | 打开工作区文件模糊补全选择器（支持 `@file:L1-L2`） |
| `Tab` | 在 `@file` / `/` 菜单中补全选中项；在 `/effort` 滑块、审批条与 `setup` 向导中移向下一项 |
| `←` / `→` | 在 `/effort` 横轴滑块中左右调节档位（亦支持 `h`/`l`/`Home`/`End`）；在审批条中切换选项 |
| `Shift+Tab` | 在 `/effort` 滑块、审批条与 `setup` 向导中反向移动（权限档位通过 `/mode` 或 `--mode` 切换） |
| `Ctrl+O` | 在主屏展开最近一次已定稿的思考正文 |
| `Ctrl+V` / `Alt+V` | 显式异步读取剪贴板图片并暂存为附件 |
| `Backspace` | 输入框为空且存在待发送图片附件时，移除最后一张附件 |
| `Esc` | 按单焦点优先级执行：关闭当前选择器/滑块 → 拒绝当前权限审批 → 取消运行中的钩子或模型回合 |
| `Ctrl+C` | 先关闭打开的选择器/滑块；运行中取消当前回合/钩子；空闲时干净退出 |
| `Ctrl+D` | 空闲且输入为空时干净退出 |

## 权限与工具

通过 `--mode` 或 `/mode` 切换四档权限：

| 档位 | 工作区文件 | Shell 命令（`run_command`） |
| --- | --- | --- |
| `default` | 只读自动放行，写入需确认 | 仅经严格审定的安全只读子集自动放行，其余逐条确认 |
| `work` | 允许读写 | 各段均命中 `allow_commands` 且无重定向时自动放行，其余确认 |
| `plan` | 仅允许读，拒绝写 | 可判定只读的命令自动放行，非只读命令直接拒绝 |
| `yolo` | 允许读写 | 普通命令自动放行，高危黑名单命令仍强制人工确认 |

- **四态决策**：交互审批条提供 `Deny`（拒绝）、`Once`（仅本次）、`Session`（本会话同类放行，`/new` 立即失效）、`Always`（按规范项目路径写入用户目录持久白名单）。审批条期间冻结草稿并拦截粘贴，防止误批。
- **不可记忆边界**：复合命令、管道、重定向、解析异常及高危黑名单命令**一律不可记忆**（`Session`/`Always` 禁用）；文件写操作仅支持 `Once` 与 `Session`。
- **规则配置**：`deny_commands` 与 `protect_paths` 在各档位恒生效；Shell 子进程从工作目录启动，不宣称为操作系统沙箱。 [权限决策](../internal/permission/permission.go) · [命令规则](../internal/permission/execute.go)

```toml
[permissions]
mode = "default"
allow_commands = ["go build", "go test"]
deny_commands = ["git push --force"]
protect_paths = ["*.env", ".git/**"]
```

内置工具清单：`read_file`、`write_file`、`edit_file`（先读后改 + 外部改动检测）、`glob`、`grep`、`run_command`、`list_background_tasks`、`task_output`、`task`（一层隔离读写受限子代理）、以及默认关闭的 `web_fetch`。

## 项目指令与自定义命令

主会话每次收到新问题时，在工作目录按 `AGENTS.md`、`CLAUDE.md`、`MINICODE.md` 顺序读取首个存在的文件，按字符预算追加到系统提示词，并在 `inspect` 中如实上报指令来源。

在 `.minicode/commands/` 下放置 Markdown 文件即可定义项目斜杠命令（例如 `.minicode/commands/review.md` → `/review cmd/minicode`）：

```markdown
# 审查指定目录

审查 {{arg}} 中的改动，列出需要复核的文件和原因。
```

首行标题作为菜单说明，正文作为提示模板；文件名仅允许小写字母、数字和连字符，且避开内置命令名。`{{arg}}` 展开为整段参数，省略时参数追加至正文末尾；未知占位符会报错。

### `[agent]` 配置项

| `[agent]` 字段 | 缺省值 | 用途 |
| --- | --- | --- |
| `project_instructions` | `true` | 是否自动加载项目指令文件 |
| `instructions_budget` | `8000` | 项目指令字符预算（下限 `100`） |
| `custom_commands` | `true` | 是否加载 `.minicode/commands/` 自定义命令 |
| `todo_tool` | `true` | 当前未接入主运行引擎（仅保留用于 `make eval` 评测兼容） |
| `command_timeout_ms` | `60000` | 命令前台超时毫秒数（下限 `5000`） |
| `interactive_extra_commands` | `[]` | 追加需要交互终端的命令名列表 |
| `max_turns` | `0` | 每次提问的轮数上限（`0` 表示不限；最后一轮停用工具做收尾） |
| `max_tokens` | `0` | 单次生成输出上限（`0` 表示协议默认；非零下限 `256`） |
| `api_retries` | `10` | 瞬时网络/服务端错误的重试次数（`0` 表示不重试） |
| `tool_output_max_lines` | `50` | 单个工具输出保留最大行数（下限 `20`） |
| `tool_output_max_chars` | `4000` | 单个工具输出保留最大字符数（下限 `1000`） |
| `background_notify` | `true` | 后台命令结束时自动唤醒新一轮模型调用 |
| `loop_detection` | `true` | 重复工具调用死循环检测（子代理恒开） |
| `turn_compaction` | `true` | 轮边界按完整工具调用组自动压缩上下文 |
| `parallel_tools` | `true` | 对同批只读工具并发执行 |
| `prompt_cache` | `true` | 启用 Anthropic 协议 prompt caching 断点 |
| `steer_queue` | `false` | 是否允许忙时排队文本在轮边界直接纠偏运行中回合 |

## 图片附件与 `web_fetch`

### 图片附件（`[attachments]`）

- 通过 `Ctrl+V` / `Alt+V` / `/paste` 读取剪贴板图片（Linux 依赖 `wl-paste` 或 `xclip`，macOS 依赖 `pngpaste`），或通过 `/attach <path>` 读取工作区内图片。
- 单轮最多暂存 **4 张**、总解码字节上限 **8 MiB**、异步加载超时 **5 秒**，并有像素与文件头校验；大图片落盘为会话记录引用的独立私有旁路文件，避免撑爆单行 JSONL。

```toml
[attachments]
enabled = true          # false 时图片仅保留占位文案，不发给模型
max_edge = 2000         # 长边像素上限（0 = 默认 2000）
max_bytes = 4500000     # 处理后单图字节上限（0 = 默认 4.5MB）
jpeg_quality = 80       # 转码 JPEG 质量 1-100（0 = 默认 80）
auto_resize = true      # 超限时自动等比缩放
svg_to_png = true       # SVG 经本机 rsvg-convert / inkscape / ImageMagick 转 PNG
formats = "png,jpg,jpeg,gif,webp,svg"
```

### 网络读取（`[web_fetch]`）

`web_fetch` 默认关闭，仅在全局配置（或受信任项目配置）显式开启后向模型暴露，使用独立网络权限：

- 仅允许 `http` / `https` 与安全端口，按 OWASP SSRF 防护原则逐层校验目标地址、DNS 解析结果、实际连接 IP 与逐跳重定向，拦截回环、内网、链路本地、保留网段及云元数据端点，不携带凭据，禁止 HTTPS 降级。
- 限制单次超时、响应体大小、最大重定向次数与并发数，并将返回正文显式隔离为不可信数据。

```toml
[web_fetch]
enabled = false         # 设为 true 启用
allow_hosts = []        # 允许免问域名规则（如 "docs.example.com"）
deny_hosts = []         # 显式拒绝域名规则（未信任项目也可追加）
timeout_ms = 15000      # 单次请求超时（上限 60000）
max_bytes = 524288      # 响应体上限（默认 512 KiB，上限 2 MiB）
max_redirects = 3       # 最大重定向次数（0 = 禁跳，上限 5）
max_concurrent = 2      # 最大并发数（上限 8）
```

## MCP 工具

在全局配置或**受信任**项目配置中可声明通过 stdio 通信的 Model Context Protocol（MCP）服务，工具注册为 `mcp_<服务名>_<工具名>`。

```toml
[mcp]
allow = ["docs"]        # 对整个服务免问（权限决策仍记入审计日志）

[mcp.docs]
command = "/absolute/path/to/docs-mcp"
args = []
env = { LOG_LEVEL = "warn" }
env_vars = { API_KEY = "DOCS_API_KEY" } # 启动时解析宿主变量，缺失会点名报错
timeout_ms = 30000                      # 默认 30000，下限 1000
```

- 在 `default` 档，未列入 `[mcp].allow` 的 MCP 工具调用默认需要确认（`CanRemember=false`）；切换到 `plan` 档时，MCP 同步受限；未受信任项目的 `.minicode.toml` 中的 `[mcp]` 配置不会生效、绝不拉起子进程。
- 交互会话与 `--print` 非交互模式共用统一引擎的 stdio MCP 接入：非交互模式下未列入 `[mcp].allow` 的 MCP 工具按默认规则拒绝并落入审计，列入 `[mcp].allow` 的服务正常执行并在退出时自动清理全部子进程组。
- 会话内可用 `/mcp` 查看各服务状态（`ready`/`idle`/`stopped`/`error`）、放行标记（`auto`/`ask`）、已发现工具预览与脱敏诊断；用 `/mcp reconnect [name]`（别名 `refresh`）重连并刷新工具清单，用 `/mcp stop <name|all>` 停止运行中的服务。

## 会话与审计

会话以追加写入的 JSONL 事件流保存在 `~/.minicode/sessions/`（目录 `0700`、文件 `0600`），按规范工作区绝对路径 + 稳定哈希隔离项目（区分不同 git worktree）。同一条事件流同时驱动 UI 展示、`--resume` 回放、`minicode inspect` 与 `minicode stats`。

```sh
minicode sessions                         # 列出当前项目会话
minicode --resume <id>                    # 恢复指定会话
minicode -c                               # 续聊最近一次会话
minicode inspect --latest                 # 核查最近会话请求/压缩/工具/用量
minicode inspect <id> --turn 2 --json     # 以 JSON 输出第 2 轮审计报告
minicode inspect --latest --export out.json # 导出脱敏审计 JSON
minicode stats --days 7                   # 统计近 7 天用量
```

## 本地开发检查

本地交付前运行 `make check`，依次执行 `gofmt` 检查、`make build`、`make vet`、`make test` 与 `internal/` 竞态测试；改动 `cmd/minicode/` 或 `internal/ui/` 时补跑 CLI 竞态测试。

```sh
make check
go test -race ./cmd/minicode/...
```

## 运行评测

在源码仓库根目录运行 `make eval`（或 `minicode eval`）。评测读取 `internal/agent/agent.go` 作为分页阅读夹具，并为每项任务创建独立临时目录。模型任务会向已配置服务发起真实调用，可能产生费用。

评测默认自动选择同厂商最新版本 `-flash` 型号以避免主力模型高峰过载，也可用 `MINI_EVAL_MODEL` 显式指定。[选型规则](../internal/eval/model.go)

25 项任务覆盖读写与精确编辑、目录越界防护、命令拒绝、搜索、多文件重构、项目指令与预算、会话恢复/续聊、后台任务、MCP 权限审计、待办及子代理隔离等行为。通过标准为 **25/25 全部通过**，且总耗时不超过同次基线的 **2.5 倍**。结果写入 `test/results/latest.json`，并追加到本机 `test/results/history.jsonl`。 [评测入口](../internal/eval/runner.go) · [CI 工作流](../.github/workflows/ci.yml)
