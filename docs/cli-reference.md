# CLI 使用参考

首次安装和任务示例见 [README](../README.md)。本页中的项目配置、指令文件和自定义命令都以 minicode 的工作目录为基准。

## 启动与工作目录

在要处理的项目目录运行 `minicode`。默认工作目录是启动时所在的目录，`MINI_AGENT_DIR` 可以覆盖它。Go 安装的命令位于 `GOBIN`，未设置时通常位于 `$(go env GOPATH)/bin`。

| 操作 | 命令 |
| --- | --- |
| 启动交互会话 | `minicode` |
| 从只读探索开始 | `minicode --mode plan` |
| 指定主题 | `minicode --theme eclipse` |
| 续本项目最近一次会话 | `minicode -c` 或 `minicode --continue` |
| 列出会话并选择一个恢复 | `minicode sessions`，然后 `minicode --resume <id 或唯一前缀>` |
| 查看最近 7 天用量 | `minicode stats --days 7`，默认窗口为 30 天 |
| 查看命令行参数或会话内命令 | 终端里用 `minicode --help`，会话里用 `/help` |

接入管道时按行读取输入。普通终端提示符、工具结果和回答都可能出现在输出中，无显式主题时使用 `plain` 基线。可用下面的命令查看本地帮助。

```sh
printf '%s\n' '/help' '/exit' | minicode
```

## 配置模型

默认使用 Anthropic 协议。对接 GLM 中转时，在终端导出 `ANTHROPIC_BASE_URL` 和 `ANTHROPIC_AUTH_TOKEN`，或把它们填入工作目录的 `secret.env`。文件中的值补充当前环境中缺失或为空的变量。将本地凭据文件加入所在项目的 Git 忽略规则，模型名称可以单独配置。 [凭据模板](../secret.env.example)

| 设置 | 生效方式 |
| --- | --- |
| 模型名称 | 优先使用当前 provider 的 `model`，其次为 `MINI_AGENT_MODEL`、`ANTHROPIC_MODEL`，最后使用内置默认值 `glm-5.3-flash` |
| 提示词风格 | `MINI_AGENT_PROFILE` 可选 `default`、`careful`、`bold` |
| 会话中切换 | `/model` 打开选择器，`/model <provider 名或模型 ID>` 直接切换 |
| 思考强度 | `/effort` 选择 `low`、`medium`、`high`、`xhigh`、`max`，`/effort off` 关闭。该设置调整思考程度，输出 token 上限另由适配器管理 |

工作目录的 `.minicode.toml` 可以声明多个 provider。只有一个时可自动选择，有多个时用顶层的 `default_provider` 指定。合并本页的 TOML 示例时，把 `default_provider` 和 `theme` 等顶层键放在第一个表头之前。只有旧配置文件 `.mini-agent.toml` 时仍可沿用。配置项拼写错误或取值非法时，启动会报告相应字段。

接入 OpenAI 兼容服务时，把示例里的模型 ID 换成服务提供的名称，并设置 `TEAM_MODEL_URL` 和 `TEAM_MODEL_KEY`。URL 应包含服务要求的路径前缀（例如 `/v1`），适配器会在其后追加 `/chat/completions`。允许匿名访问的端点可以省略 `api_key_env`。

```toml
default_provider = "team"

[provider.team]
protocol = "openai-compat"
model = "your-model-id"
base_url_env = "TEAM_MODEL_URL"
api_key_env = "TEAM_MODEL_KEY"
```

另一种 `protocol` 是 `anthropic`。它使用 Anthropic SDK 的凭据变量 `ANTHROPIC_AUTH_TOKEN` 或 `ANTHROPIC_API_KEY`。TOML 中的 `base_url_env` 和 `api_key_env` 填的是环境变量名。

## 权限与工具

通过 `--mode` 选择初始权限，在交互终端可用 `Shift+Tab` 切换。下面是模型调用内置文件、命令工具时的行为。

| 档位 | 工作目录内的文件 | Shell 命令 |
| --- | --- | --- |
| `default` | 允许读写 | 默认逐条确认 |
| `work` | 允许读写 | 各段都命中允许前缀且没有重定向时自动放行，其余询问 |
| `plan` | 允许读，拒绝写 | 可判定只读的命令自动放行，普通写命令被拒绝 |
| `yolo` | 允许读写 | 普通命令自动放行 |

`deny_commands` 和 `protect_paths` 在各档位生效。命令先检查显式拒绝规则。命中内置危险命令名单时，包括 `yolo` 在内的各档位都需要当次人工确认。允许前缀按词边界匹配。`protect_paths` 限制内置文件工具的写入。Shell 子进程从工作目录启动，实际可以访问的资源由操作系统权限决定。

```toml
[permissions]
allow_commands = ["go build", "go test"]
deny_commands = ["git push --force"]
protect_paths = ["*.env", ".git/**"]
```

收到确认时，`y` 允许一次，`a` 请求记住授权，`N` 拒绝。命令授权在 `work` 档会写入项目的允许规则，**该规则只在 `work` 档参与自动放行**；`default` 档保持逐条确认，`a` 只在本会话内记住同一条命令，不写入配置。危险名单中的命令每次单独确认。子任务（`task`）的授权按启动时的 `--mode` 判定，不随 `Shift+Tab` 变化；它的确认框同样按该档位标明范围，并且不提示切档，`default` 档下的「总是允许」只在这一次子任务内生效。全屏模式下，确认框的「总是允许」选项会标明这次授权的范围（仅本会话、写入配置或仅此一次）；命令等待确认、执行中和被拒绝时，工具行分别写「等待确认」「运行中」和拒绝原因，耗时只计实际执行的时间。关闭命令尾盒时，命令完成的工具行会把退出码之后的第一条真实输出拼在状态后面（例如 `exit 0 · hello`），不必展开就能看到实际结果。**这些生命周期字形与真实输出预览只在交互 TTY 的固定布局（非 plain 主题）里出现**；管道 / 非 TTY 即使显式 `--theme eclipse` 或用 TOML 指定主题，也保持原有工具行文本（如 `exit 0 · 10ms`、非零退出仍显示退出码），plain 输出逐字节不变。 [命令判定顺序](../internal/permission/execute.go) · [授权处理](../internal/permission/gate.go)

内置 `glob`、`grep` 用于搜索，`read_file`、`write_file` 和 `edit_file` 处理工作目录内的文件。`edit_file` 需要先读取目标文件，再按原文做精确替换。`run_command` 运行非交互 Shell 命令，`/tasks` 可查看转入后台的任务；模型侧用 `list_background_tasks` 查状态、`task_output` 读回完整输出。`task` 可委派隔离的子任务并把报告交回主会话，子任务仅使用其可用的工具集，委派深度为一层。

## 项目指令与自定义命令

主会话每次收到新问题时，在工作目录按 `AGENTS.md`、`CLAUDE.md`、`MINICODE.md` 的顺序读取首个存在的文件，把指令追加到系统提示词。`/init` 可在项目缺少 `AGENTS.md` 时调用模型生成初稿。

在 `.minicode/commands/` 下放入一个 Markdown 文件就能定义一条斜杠命令。例如，创建 `.minicode/commands/review.md`，写入以下内容，重启后输入 `/review cmd/minicode`。

```markdown
# 审查指定目录

审查 {{arg}} 中的改动，列出需要复核的文件和原因。
```

首行标题是菜单中的说明，正文是发给模型的提示。文件名可用小写字母、数字和连字符，且需避开内置命令名。`{{arg}}` 展开为整段参数，省略该占位符时参数会追加到正文末尾。`{{selection}}` 是预留位，目前展开为空串。未知占位符会报错。输入 `/help` 可查看已加载命令。

项目指令和展开后的命令会进入模型上下文，提示和工具结果还可能记入会话日志。凭据请通过环境变量传递。配置可控制注入范围和工具行为。

| `[agent]` 字段 | 缺省值 | 用途 |
| --- | --- | --- |
| `project_instructions` | `true` | 加载项目指令 |
| `instructions_budget` | `8000` | 项目指令字符预算，最小值为 100 |
| `custom_commands` | `true` | 加载项目斜杠命令 |
| `todo_tool` | `true` | 向模型提供待办工具 |
| `command_timeout_ms` | `60000` | 命令前台超时，最小值为 5000 毫秒 |
| `interactive_extra_commands` | 空列表 | 追加需要交互终端的命令名，供命令工具识别 |
| `max_turns` | `0` | 每次提问的轮数上限，0 表示不限。到达上限的最后一轮停用工具，由模型给出收尾总结 |
| `api_retries` | `10` | 模型调用遇到限流、过载、服务端故障等瞬时错误时的重试次数，0 表示不重试。额度用尽、鉴权失败和请求本身有错不会重试 |
| `tool_output_max_lines` | `50` | 单个工具输出保留的最大行数，超出部分截断。`read_file` 每页行数 = 该值 − 5。最小值 20 |
| `tool_output_max_chars` | `4000` | 单个工具输出保留的最大字符数，超出部分按字符截断。最小值 1000 |
| `background_notify` | `true` | 超时转后台的命令结束时，自动读取其输出并开启新一轮模型调用，无需用户再发消息。设为 `false` 时只在界面标记完成，结果需用 `task_output` 读取 |
| `loop_detection` | `true` | 重复工具调用检测：最近 10 轮里同一「工具名 + 入参 + 输出」重复出现 5 次即判定死循环，停止本轮并在答复下方点名。入参或输出在变化的长任务不会触发。子代理恒开 |
| `turn_compaction` | `true` | 轮边界压缩：长任务中途每轮调用模型前按阈值（与对话边界压缩同一个阈值）检查历史，超阈值即压缩为摘要并保留最近 2 回合的完整工具调用，一问之内不再只增不减。设为 `false` 时只在提问后压缩 |

## 会话与用量

会话保存在 `~/.minicode/sessions/`，每个会话是一份追加写入的 JSONL 事件流。恢复时根据记录重建消息和状态，历史工具调用只回放其结果。首次运行时若只有旧的 `~/.mini-agent/`，程序会尝试将其迁移到新目录。

| 会话内命令 | 用途 |
| --- | --- |
| `/new`、`/clear` | 开新会话，`/clear` 同时清屏 |
| `/sessions`、`/resume <id>`、`/continue` | 列出本项目会话、恢复指定会话或续最近一次 |
| `/rename <名称>` | 为当前会话命名 |
| `/fork` | 把当前历史复制到新会话，返回新 ID。用 `minicode --resume <新 ID>` 进入分叉 |
| `/undo`、`/redo` | 在对话历史中撤销或重做最近一次提问。文件系统保留已经落盘的编辑 |
| `/compact`、`/export` | 将较长历史压缩为摘要，或将当前对话导出成 Markdown |
| `/status`、`/usage` | 查看运行状态、模型和用量。终端也可用 `minicode stats` 读取统计 |

## 终端与键位

Linux 终端支持逐键编辑。终端高度足够且主题带输入框时，顶部显示身份栏，中部滚动（80×24 下紧凑底栏留出 19 行正文），底部保留输入框；窗口缩放时滚动区与输入框按新尺寸重排。较矮的窗口退回行式布局。管道和缺少逐键支持的终端按行读取。

| 操作 | 默认键位或输入 |
| --- | --- |
| 提交与换行 | `Enter` 提交，`Ctrl+J` 换行。支持相应键盘协议的终端也可用 `Shift+Enter` 或 `Alt+Enter` |
| 编辑输入 | `Home` / `Ctrl+A` 到行首，`End` / `Ctrl+E` 到行尾，`Delete` 删除光标处的字符。`Ctrl+W` 删前一词，`Ctrl+U` 删到行首，`Ctrl+K` 删到行尾 |
| 找回输入 | ↑ / ↓ 浏览历史，`Ctrl+R` 反向搜索。输入历史保存在 `~/.minicode/history.jsonl` |
| 选取文字 | 固定布局里程序接管鼠标（滚轮用于滚动对话区），选字需按住 `Shift` 拖拽；行模式下直接拖拽选字，但从行模式打开的全屏面板（待办 / 键位 / diff 等）打开期间同样需按住 `Shift`，关闭面板即恢复 |
| 回看输出 | 固定布局里用 `PageUp` / `PageDown` 翻页，开始输入会回到底部 |
| 检查工具结果 | 富主题固定布局里用 `Ctrl+O` 打开全场查看器：可回看本轮所有工具历史，`↑↓` / `PgUp` / `PgDn` / `Home` / `End` 滚动，`Enter` / `Space` 展开明细，`/` 输入查询后用 `n` / `N` 跳命中；选中写入 / 编辑块且快照可信时按 `d` 打开全屏 diff，`v` 导出编辑，`[` 把全文灌回终端 scrollback 并转行模式，`q` / `Esc` 退出。查看器保留主题色、diff 色与语法色，长行按宽度折行；只有 `[` 灌回与 `v` 导出是剥色纯文本。查看器和 diff 都跟随窗口缩放 |
| 忙时排队 | 模型工作中按 `Enter` 把消息入队（不会立刻回显），输入框上方显示「已排队 N 条 · 本轮结束后按序发送」；真正发送时按顺序补回显，仍可继续预打草稿 |
| 选字 | 固定布局里按住 `Shift` 拖拽选字（终端原生手势，不可改键）；行模式直接拖拽 |
| 打断或撤销 | 工作中可用 `Esc` 或 `Ctrl+C` 中断当前任务。空闲且输入为空时连续按两次 `Esc` 可撤销最近一次提问 |
| 引用文件 | 在提问中输入 `@path` 或 `@path#L20-45`，把文件或指定行段附到本次请求 |
| 让模型看图 | `@shot.png`，或让它 `read_file` 一个图片文件（png / jpg / jpeg / gif / webp / svg）。模型收到的是图片本身，不是文本 |

`[ui]` 控制界面行为。`resize_debounce_ms` 默认 50 毫秒，`0` 使用默认值。`task_progress` 和 `esc_esc_undo` 默认开启。`context_window` 可覆盖底栏用于显示上下文占用的 token 容量，GLM 的内置显示值为 1,000,000。`show_key_hints` 默认开启：带框主题的输入框底边框右端显示四条键位提示（键位面板、切换档位、工具输出、`Shift+拖拽 选字`），键名跟随 `[keys]`，窗口窄时从右往左整条省略；设为 `false` 底边框恢复纯横线。行模式（非固定布局）不显示。

`[ui].command_tail_lines` 设置主会话模型命令的运行尾行数。默认 `4`，允许 `3`–`5`；显式 `0` 同时关闭运行和失败尾盒，恢复首输出摘要。仅 TTY 固定布局（圆角或双线输入框、高度至少 16 行、非 plain）启用。运行中按 `Ctrl+O` 临时折叠或继续查看最新输出。成功后只显示退出码与耗时；非零退出时，尾盒为最近含可见文字的 stderr 诊断优先保留最多 6 行，余位用最近的合并输出补齐，按实际收到的顺序显示。没有 stderr 时显示 stdout。忙时可展开最多 30 行明细，同一批诊断各保留一次。无输出的失败只显示退出状态；中断保留最近收到的最多 6 行。超时转后台先收起，到真实退出后更新原卡。权限等待与拒绝没有尾盒。

`[ui].inline_diff_lines` 设置固定布局富主题中写入和编辑卡片的紧凑 diff 行数上限，默认 `6`，允许整数 `4`–`8`，含省略提示行。设为 `0` 关闭紧凑预览，保留可信的标题增删行汇总。忙时 `Ctrl+O` 切换明细，空闲时打开全场查看器。行模式、`plain` 和非 TTY 沿用原有工具行。

`[ui].group_exploration` 默认 `true`，设为 `false` 恢复逐工具卡。它仅在主会话模型的非 `plain` TTY 固定布局中生效，需要圆角或双线输入框且终端至少 16 行。同一模型响应内连续执行的 `glob`、`grep`、`read_file` 从第二项启动时原位成组。组内显示正在运行项与每个失败原因，成功项收进计数，`grep` 的「无匹配」计为成功。忙时 `Ctrl+O` 对组无动作，空闲时可在全场查看器按调用顺序检查各项与分页参数。子代理和 `! SHELL` 沿用原输出路径。

`paste_image` 控制粘贴图片：剪贴板里有图时，自动落临时文件并把 `@路径` 插进输入（Linux 需要 `wl-paste` 或 `xclip`，macOS 需要 `pngpaste`）。`auto`（默认）在每次粘贴时探测；`key` 只在按 Ctrl-V（可在 `[keys]` 改绑 `paste_image`）时探测，没图提示一行；`off` 关闭。Linux 下按 PNG → JPEG → 任意图片类型的顺序向剪贴板要图；微信等应用写入的 BMP 会自动转成 PNG。在文件管理器里「复制图片文件」后粘贴（剪贴板里只有文件 URI、没有位图）同样生效：首条是本地图片文件就复制进粘贴临时目录。

`[attachments]` 控制图片附件。默认开启：长边超过 2000 像素自动等比缩小，单图超过 4.5MB 或无法处理时改为占位文本，SVG 经本机的 `rsvg-convert` / `inkscape` / ImageMagick 转成 PNG（未安装则占位）。两种协议都支持：anthropic 协议发 `image` 块，openai-compat 发 `image_url` data URL。图片随会话 JSONL 落盘，`--resume` 后模型仍能看到。

```toml
[attachments]
enabled = true          # false = 图片只给占位文案，不送给模型
max_edge = 2000         # 长边像素上限，0 = 默认
max_bytes = 4500000     # 处理后单图上限，超出改占位
jpeg_quality = 80       # 需要转码时的 JPEG 质量（PNG 保持 PNG）
auto_resize = true      # false = 超限不缩放，直接占位
svg_to_png = true       # false = SVG 占位
formats = "png,jpg,jpeg,gif,webp,svg"  # 允许的扩展名白名单
```

用 `[keys]` 把一个动作绑定到一个可用键位。例如，将工具详情改到 `Alt+O`。

```toml
[keys]
tool_view = "alt+o"
```

重名绑定、未知动作和不可达键会点名报错。权限选择键、取消键以及原生提交、补全和退格键使用固定语义。带修饰符的具名键支持 `shift+tab` 与 `alt+backspace`。 [可配置动作与默认键位](../internal/keybind/keybind.go)

## 主题

内置主题有弦月夜 `eclipse` 和纯文本基线 `plain`。`/theme` 列出可用主题，`/theme <名>` 在交互会话中切换。启动时 `--theme` 优先于 `.minicode.toml` 顶层的 `theme`。交互终端默认用 `eclipse`，管道和评测使用 `plain`。旧配置键 `[ui].theme_auto` 仍可读取，已退出主题选择流程。

旧主题名 `spectrum`、`paperwhite` 和 `phosphor` 已移除。更新启动参数、`theme` 或 `[themes.<名>].base` 时，可选 `eclipse` 或 `plain`；旧名会触发列出可用主题的错误。

`eclipse` 默认显示欢迎卡。终端至少 50 列时，卡片左侧显示 4×8「弦月抱日」，银月取 `colors.fg`，金日取 `colors.accent`。欢迎区宽度封顶 80 列。设 `[ui].show_key_hints = false` 可隐藏欢迎卡的第 5 行。

在 `[themes.<名>]` 下从内置主题派生，只填写需要修改的字段。

```toml
theme = "mine"

[themes.mine]
base = "eclipse"
prompt = "❯ "
tool_glyph_ok = "✔"
tool_glyph_err = "✖"
tool_duration_color = "#8A8A8A"
status_git_glyph = "⎇"
status_mode_pill = true
chip_bg = "#1E1E2E"           # 状态栏徽章底色(#RGB/#RRGGBB):不写 = 反色药丸(块为段色、字为终端背景)
menu_keycap_color = "#5CE0FF"
cursor = "▮ #FFD166"          # 输入光标(反色覆盖格)的块色;字形段仅为兼容保留,不渲染

[themes.mine.colors]
accent = "#FF60FF"
```

工具行模板支持 `{status}` 和 `{duration}`，`tool_glyph_run` 可更换运行中与等待确认的标记，`tool_glyph_err` 同时用于执行失败和未执行（拒绝）。`input_frame`、`placeholder` 可改输入框，`status_segments` 可调状态行顺序。diff 颜色由 `diff_add`、`diff_del`、`diff_context`、`diff_hunk`、`diff_lineno` 控制，`diff_linenoe` 是行号颜色的兼容拼写。`status_mode_pill` 开启后档位显示为药丸，与 `eclipse` 的状态徽章使用同一种反色样式（块为段色、字为终端背景色，块内左右各留一格），按档位着色（work = Ok 绿 / plan = Warn 橙 / yolo = Err 粉红，default 不画药丸）。设置 `chip_bg`（只接受 `#RGB` / `#RRGGBB`）则改为实心底（段色 15% 混入 `chip_bg`），写错会点名主题与 `chip_bg` 报错。`cursor` 定制全屏模式下的输入光标块色（反色覆盖格：光标覆盖在打字点的字符上，`"█"` 或 `"█ #FFD166"`；缺省自动取主题的 selection/accent 色，plain 用纯反色；字形段仅为兼容旧主题文件保留，不再渲染），全屏模式下所有主题都会显示光标，行模式沿用终端光标。 [主题字段](../internal/config/theme.go) · [TUI 外观规格](../.claude/tui-preview.html)

开发主题时，可在修改前后分别设置 `MINICODE_CAPTURE=before`、`MINICODE_CAPTURE=after`，运行 `go test -count=1 -run TestCaptureSnapshots ./cmd/minicode`。两次的 ANSI 样本按阶段和主题名保存在 `test/results/` 下。

## MCP 工具

minicode 可以启动通过标准输入输出通信的 Model Context Protocol（MCP）服务，将其工具注册为 `mcp_<服务名>_<工具名>`。把 `command` 换成已安装且信任的服务程序，`args` 按该服务的启动说明填写。下面的配置把宿主变量 `DOCS_API_KEY` 传给服务进程的 `API_KEY`。

```toml
[mcp.docs]
command = "/absolute/path/to/docs-mcp"
args = []
env_vars = { API_KEY = "DOCS_API_KEY" }
timeout_ms = 30000
```

- **发现工具。** 启动 minicode 时会短暂启动已配置的服务，取回工具清单后停止进程。模型调用其工具或用户在 `/mcp` 面板预热时，再建立连接。选择服务后可用 `p` 预热、`s` 停止。
- **设置环境。** `env` 直接保存字面值，适合普通设置。`env_vars` 保存变量名，在服务进程启动时解析，缺失变量会报告名称。`timeout_ms` 默认 30000，最小值为 1000 毫秒。失败详情可在 `/mcp` 查看。
- **授权调用。** 在 `default` 档，MCP 工具调用默认需要确认。在 `[mcp]` 中设置 `allow = ["docs"]` 会对整个服务免问，权限决策仍记入会话。服务程序以本机进程权限运行，加入配置即意味着信任该程序。

## 本地开发检查

`make build` 把可执行文件写到 `bin/minicode`，`make vet` 进行静态检查，`make test` 运行 Go 测试。部分 CLI 和模型适配器测试需要在本机回环地址启动模拟服务。

如果配置测试报告内置模型与预期不符，先检查当前终端是否覆盖了默认模型名。可以用 `env -u MINI_AGENT_MODEL -u ANTHROPIC_MODEL make test` 仅为这次测试取消覆盖。

## 运行评测

在 minicode 源码仓库根目录运行 `make eval`。评测会读取 `internal/agent/agent.go` 作为分页阅读任务的夹具，并为每项任务创建独立临时目录。模型任务会把评测提示和相应的工具结果（含读到的源码片段）发送给已配置的模型服务，可能产生费用。`/new` 和 `@` 的非交互 CLI 场景使用本机模拟模型端点。

评测不直接使用默认模型，而是改用同厂商的 flash 系列：启动时读取模型服务的模型清单，选择同厂商、以 `-flash` 结尾且版本最高的型号，不写死具体型号。原因是主力模型在高峰期容易过载并返回 HTTP 529。设置环境变量 `MINI_EVAL_MODEL` 可以显式指定评测模型。评测开场会打印实际使用的模型和选型原因。 [选型规则](../internal/eval/model.go)

25 项任务覆盖文件读取和编辑、命令拒绝、目录边界、搜索、多文件修改、项目指令、会话回放、后台任务、MCP 权限审计、待办及子代理隔离等行为。前 10 项顺序执行，作为同次耗时基线。其余任务最多同时运行 4 项，结果按固定顺序输出。评测中模型调用的重试上限为 20 次。

通过条件是 **25 项全部通过**，且场景执行总耗时不超过同次基线的 **2.5 倍**。结果覆盖写入 `test/results/latest.json`，包含实际使用的模型、每项耗时、token 用量、总耗时和基线耗时；同时追加一行到本机 `test/results/history.jsonl`（不入库），并与上一条对比打印「回归 / 修复 / 波动」，用于区分中转波动与代码回归。GitHub CI 自动执行 `make build`、`make vet`、`make test`，真实模型评测由开发者手动运行。 [评测入口](../internal/eval/runner.go) · [CI 工作流](../.github/workflows/ci.yml)
