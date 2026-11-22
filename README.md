# minicode

个人 CLI code agent:跑在终端里的编程助手,单用户,GLM 中转。Go 单模块实现——读得完,改得动,每个决策讲得出为什么。

## 快速开始

```bash
go install ./cmd/minicode     # 二进制装到 ~/go/bin(确保在 PATH)
minicode                      # 在任意项目目录启动;工具读写圈死该目录
```

- 终端缺 `ANTHROPIC_*` 时,把密钥写进项目根的 `secret.env`(已 gitignore;真实环境变量优先,密钥永不进 git)
- `MINI_AGENT_MODEL` / `MINI_AGENT_PROFILE`(default/careful/bold)可切
- 开发期:`make build` / `make install` / `make test` / `make eval`
- GitHub Actions 在推送 `main` 或提交、更新 PR 时运行 `make build`、`make vet`、`make test`。真实模型评测通过 `make eval` 手动运行。

## 能力一览

- 问答 + 多轮工具循环:`read / write / edit / glob / grep / run_command`,20 轮上限;edit 强制 read-before-edit
- 行式 TUI(#31):吉祥物启动横幅、边框输入框(逐键重绘、多行粘贴框内展开、空缓冲暗色占位)、CC 形态底栏(user@host · cwd · git 分支 · model · 档位 · tokens · turn)——全部按主题令牌渲染
- 权限四档 `--mode default|work|plan|yolo`,REPL 内 Shift+Tab 热切;命令确认门(y 一次 / a 总是 / N 拒绝),判定落会话事件流可审计
- 会话 JSONL 事件流(逐事件 fsync):`minicode sessions` 列表、`--resume <id>` 续聊、`minicode stats` 用量统计
- task 子代理(隔离、报告回传、禁嵌套);单输出截断 + 对话边界摘要压缩
- 内置斜杠命令全家桶(`/new` `/resume` `/sessions` `/stats` `/theme` `/help` `/exit`),未知 `/xxx` 本地消化不发给模型
- 评测集 `minicode eval`:25 任务回归,改 prompt/代码后必跑

## 评测

`make eval` 运行固定 25 项,全部通过才返回成功。原 10 项覆盖文件、命令拒绝、分页与编辑;新增任务覆盖会话重放、项目指令、后台任务、MCP 权限和审计、todo、多文件重构、目录越界,以及 `/new`、编辑保护、搜索、子代理隔离和 `@` 附件。后五项是结合现有 issue 选择的候选,仓库没有使用频次数据,不能宣称它们是最高频场景。

每项使用独立合成夹具与临时目录;`/new` 和 `@` 使用本机模拟模型端点验证非 TTY CLI 接线,其余模型任务调用已配置的 provider,会发送评测提示、工具结果以及原有 `internal/agent/agent.go` 代码夹具。原 10 项顺序执行作为同次耗时基线,其余任务最多四项并发。终端按固定顺序输出结果;`test/results/latest.json` 记录每项耗时和 token、场景执行总耗时及基线耗时(不含进程启动与结果写盘);总时长超过同次基线 2.5 倍也视为失败。临时目录自动清理,结果文件会被覆盖。

## 主题(配置即产品的第一块)

内置四款:`plain`(默认,与无主题时代逐字节一致)、`phosphor`(磷光 CRT)、`paperwhite`(纸白,明色终端)、`spectrum`(光谱霓虹,渐变字标)。三款个性主题的完整设计规格见 [.claude/tui-preview.html](.claude/tui-preview.html)。

```bash
minicode --theme spectrum     # 旗标选主题(优先级最高)
```

REPL 内 `/theme` 看清单、`/theme <名>` 热切。自定义主题:在 `.minicode.toml` 写 `[themes.<名>]`,从内置 `base` 派生,改哪个字段写哪个字段(颜色、提示符、横幅、渐变、输入框形态 `input_frame` 与占位符、工具/回合行模板、状态行段序);typo 字段、非法颜色、缺占位符启动时点名报错。主题只属于 TTY:管道/评测/测试自动剥色,输出保持历史口径。完整示例见下方配置一节。

TTY 默认进入固定布局 alt-screen:顶部 header 常驻身份,中间输出区滚动,底部输入框钉底(矮屏 / 非 TTY 退回行式)。`PageUp` / `PageDown` 在对话区回看历史(alt-screen 下终端原生 scrollback 不可用);一打字或按 `PageDown` 回到底部。提交后先显示「思考中」转轮,工具行可读化为 `✔ bash git log … → exit 0`。`effort` 只选择思考程度(浅/中/深/更深/最深),不是 token 预算——不改 `max_tokens`;上下文窗口恒为模型支持的最大值(GLM = 1M),需覆盖时在 `.minicode.toml` 写 `[ui] context_window = <n>`。改窗重排的防抖静默期默认 50ms,可用 `[ui] resize_debounce_ms = <n>` 调整(0 = 默认)。

v2 精致行式(v0.1.0):工具行支持状态灯与耗时(可选占位符 `{status}` `{duration}` + `tool_glyph_ok/err/run`、`tool_duration_color`),状态行支持 `status_git_glyph` / `status_mode_pill`,输入框菜单支持 `menu_keycap_color`。这些令牌只对非 plain 主题生效——**plain 与历史输出逐字节一致**,当时 `make eval` 为 10/10。外观真值见 [.claude/tui-preview.html](.claude/tui-preview.html) 的「v2 精致行式规范」一节;before/after 对照可用 `MINICODE_CAPTURE=before|after go test -run TestCaptureSnapshots ./cmd/minicode` 抓取(产物在 `test/results/`,经 `.claude/capture/ansi2html.py` 转 HTML)。

v3 编辑器与实时行(2026-11-19):输入框升级为真行编辑器(光标移动、`Home`/`End`/`Delete`、`Ctrl-A/E/W/U/K`、软换行、`↑↓` 提示历史、`Ctrl-R` 反向搜索,历史落在 `~/.minicode/history.jsonl`);`Shift/Alt+Enter` 插入换行,不支持的终端退回多行粘贴。工具开始执行即落运行行,完成时原地收口,`Ctrl-O` 展开/收起最近一次输出(write/edit 显示统一 diff)。权限确认进入 alt-screen 底部模态(`↑↓` + `⏎`,也认 `y/a/N`,`Esc` = 拒绝);`Esc` 在 agent 干活时打断本回合。line-mode、plain 与非 TTY 全部走旧路径,逐字节契约与 当时 `make eval` 为 10/10。

v3.1 滚动区排版(2026-11-19):富主题按回合分块——提问前留空行、提示词字形用 Accent、思考行改为 `✦ 思考中…`、工具批次与正文之间留白;每个模型轮次后的 `turn` 统计改为整问结束只落一条收据,光谱主题的工具耗时降到 Faint。plain / 非 TTY 不参与这些排版分支;纸白没有 alt-screen,只同步思考行文案与两行回合脚注(原实现把 `\n` 按字面量打出的缺陷一并修复)。

## 项目配置 `.minicode.toml`

provider 路由 + 权限规则 + 主题,一处收口(旧名 `.mini-agent.toml` 沿用兼容);未知字段显式报错,绝不静默吞:

```toml
theme = "mine"                # 生效主题(--theme 旗标可覆盖)

[provider.glm]
protocol    = "anthropic"     # 或 "openai-compat"
base_url_env = "GLM_BASE_URL" # 密钥只以环境变量名出现,值永不落盘
api_key_env  = "GLM_API_KEY"
model       = "glm-5.3-flash"

[permissions]
allow_commands = ["go build", "go test"]   # 命令白名单(work 档免确认)
deny_commands  = ["rm -rf"]
protect_paths  = ["*.env", ".git/**"]

[themes.mine]                 # 自定义主题示例
base    = "spectrum"
prompt  = "❯ "
tool_glyph_ok    = "✔"       # v2 工具行状态灯(可选)
tool_glyph_err   = "✖"
tool_duration_color = "#5CE0FF"
status_git_glyph = "⎇"       # v2 状态行 git 字形
status_mode_pill = true      # v2 档位药丸
menu_keycap_color = "#5CE0FF"# v2 菜单选中行 ⏎ 提示
[themes.mine.colors]
accent  = "#FF60FF"
```

项目定制与外观口(2026-11-20,#54–#58):`[agent].instructions_budget`(项目指令注入预算,默认 8000、下限 100)、`[agent].project_instructions`(默认开)、`[agent].custom_commands`(默认开)、`[ui].esc_esc_undo`(默认开)、`[ui].theme_auto`(默认开)、`[keys]` 段(`action = "ctrl+j"`,未知 action/非法键/同键两用点名报错)。启动顺序:项目根 `AGENTS.md` > `CLAUDE.md` > `MINICODE.md` 首个命中注入 system prompt 尾部,每问重读;`.minicode/commands/*.md` 一文件一命令(`{{arg}}` / `{{selection}}` 占位,未知占位加载即报错;模板无 `{{arg}}` 时参数接在模板尾),菜单/补全/`/help` 同源。`/init` 扫描项目生成 AGENTS.md(已存在拒绝覆盖),`/rename <名>` 重命名会话。不参与 `[keys]` 配置的键,启动时点名报错:模态内固定键(权限 `y/a/N`、菜单 ↑↓、取消 Esc)与原生行键(Enter 提交、Tab 补全、Backspace 删除、F 功能键);「修饰键+具名键」只有 `shift+tab` / `alt+backspace` 可达。

**安全警示**:注入的项目指令、自定义命令模板都会进模型上下文与会话事件流(进而进缓存)——别把密钥写进 `AGENTS.md` 或命令模板;MCP server 是任意代码执行,配置即信任。

新增配置口(2026-11-20,#47–#50):`[agent].command_timeout_ms`(命令超时,默认 60000、下限 5000)、`[agent].todo_tool`(todo 工具开关,默认开)、`[ui].task_progress`(子代理实时进度块,默认开)、`[themes.*]` 的 `diff_add` / `diff_del` / `diff_context` / `diff_hunk` / `diff_lineno`(diff 令牌色;`diff_linenoe` 为兼容别名)。全部遵守未知字段/非法值点名报错。

## MCP(#57,作品集压轴)

`.minicode.toml` 配 `[mcp.<名>]`(`command`/`args`/`env`/`env_vars`/`timeout_ms`)即可接入 stdio MCP server;无配置时不启动任何进程。工具以 `mcp_<server>_<tool>` 进注册表,描述与输入 schema 进 system prompt 的工具清单;真正的连接惰性到首次调用(`/mcp` 面板可预热/停止)。`/mcp` 看各 server 状态与工具清单,状态也进 `/status` 总览一行。`env` 是字面值——**别把密钥写进去**(会随配置文件落盘);密钥用 `env_vars = { "API_KEY": "MY_SERVER_API_KEY" }` 间接引用,值在 spawn 期从环境变量解析,未设置启动即点名报错(与 provider 的 `api_key_env` 同一模式)。server 的 stderr 保留末尾数行,连接失败/超时的错误信息会附上,配置写错一眼可辨。

**安全边界**:MCP server 是任意代码执行,配置即信任——所以 MCP 工具默认档一律 Ask(它不在沙箱根圈内、能力未知),这不是不便而是设计。`[mcp] allow = ["<server>"]` 可整 server 放行(白名单即信任),决策照常落会话审计事件。

会话存储在 `~/.minicode/sessions/`(旧 `~/.mini-agent/` 首次运行自动迁移)。`-c/--continue` 续最近会话(新对话续写同一 JSONL,不分裂文件),`/fork` 深拷贝当前历史,`/undo`/`/redo` 用 append-only restore 事件(恢复态整段直存,跨压缩也逐消息可重放)回退/重做一问(文件系统改动不回滚)。

## 安全边界

- 密钥只在环境变量 / `secret.env`:不进代码、不进日志、不进 git 历史
- 沙箱根 = 启动目录(`MINI_AGENT_DIR` 可覆盖),工具读写圈死其中;危险命令(rm -rf / sudo / 强推)任何档位都会拦下
- 非交互路径(管道/评测/测试)输出逐字节稳定,零 TTY 假设

## 文档与开发

- 给人:[PRODUCT.md](PRODUCT.md)(产品档案与原则)、下方代码导读
- 给 agent:[AGENTS.md](AGENTS.md)(standing orders;CLAUDE.md 只是指向它的链接)
- 设计笔记:`notes/stage-0` ~ `stage-4`;路线与票据在 GitHub Issues

## 代码导读(概念 ↔ 文件)

| 概念 | 在哪 |
|---|---|
| 配置、密钥兜底、prompt + 三 profile | `internal/config` |
| 主题令牌(四内置 + 渐变/横幅/模板渲染) | `internal/theme` |
| agent loop(20 轮上限、工具错误非致命、panic 兜底) | `internal/agent` |
| provider 抽象:IR + `LanguageModel` 窄接口 + anthropic/openaicompat 双适配 + 流式 | `internal/llm` |
| 工具六件套 + 路径圈死 + 权限四档 + 确认门 | `internal/tools` + `internal/permission` |
| 上下文管理:单输出截断 + 对话边界摘要压缩 | `internal/history` |
| 会话 JSONL 事件流、resume、统计 | `internal/sessions` |
| task 子代理(隔离/报告回传) | `internal/task` |
| 评测集:25 任务 + 三条判分哲学 | `internal/eval` |
