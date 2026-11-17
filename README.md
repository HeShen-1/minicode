# minicode

个人 CLI code agent(单用户,GLM 中转)。Go 实现;前身 mini-agent(Python 原型已退役,设计笔记保留在 notes/)。

## 安装与运行

```bash
go install ./cmd/minicode     # 二进制装到 ~/go/bin(确保在 PATH)
minicode                      # REPL:任意目录启动,工具圈死该目录
minicode --theme phosphor     # 换主题启动:plain|phosphor|paperwhite|spectrum|自定义名
minicode eval                 # 10 任务评测集(改完任何东西跑这个)
minicode sessions             # 本项目历史会话列表
minicode stats                # 使用量聚合(总览/按天/Top5)
minicode --resume <id>        # 续聊历史会话
```

开发期快捷方式:`make build` / `make install` / `make test` / `make eval`。

- 工作目录 = 启动时所在目录,工具读写圈死其中(`MINI_AGENT_DIR` 可覆盖)
- 模型:GLM 中转(anthropic 协议),`secret.env` 兜底终端缺 `ANTHROPIC_*` 的场景
- `MINI_AGENT_MODEL` / `MINI_AGENT_PROFILE`(default/careful/bold)可切;权限四档 `--mode default|work|plan|yolo`,REPL 内 Shift+Tab 随手切
- 项目配置 `.minicode.toml`(provider 路由 + [permissions] 规则 + 主题;旧名 `.mini-agent.toml` 沿用兼容)
- 会话存储 `~/.minicode/sessions/`(旧 `~/.mini-agent/` 首次运行自动迁移);单测:`make test`(圈死路径、截断、compaction、确认门、审计)

## 主题(配置即产品的第一块)

内置四款:`plain`(默认,与无主题时代逐字节一致)、`phosphor`(磷光 CRT)、
`paperwhite`(纸白,面向明色终端)、`spectrum`(光谱霓虹,渐变字标)。
三款个性主题的完整设计规格见 `.claude/tui-preview.html`。

```bash
minicode --theme spectrum     # 旗标选主题(优先级最高)
```

REPL 内 `/theme` 看清单、`/theme <名>` 热切(提示词/状态行/进度行即刻换装)。

**自定义主题**:在 `.minicode.toml` 里从任意内置基座派生,改哪个字段写哪个字段,
其余继承;typo 字段、非法颜色、缺占位符都会在启动时点名报错,绝不静默失效:

```toml
theme = "mine"                # 生效主题(--theme 旗标可覆盖)

[themes.mine]
base    = "spectrum"          # 基座,默认 plain;覆盖内置同名时记得写 base
light   = false
banner  = "wordmark"          # line | quiet | boot | wordmark | off
prompt  = "❯ "
answer  = ""                  # 空串 = 正文直接开始
tool_line   = "  ⌁ {name}({input}) → {preview}"   # 占位符缺一报错
turn_line   = "  ✦ turn {turn}/{max} · in {in} out {out}"
status_segments = ["model", "mode", "tokens", "turn"]  # 段序自定
banner_gradient = ["#6B50FF", "#FF60FF", "#00E5FF"]    # wordmark 渐变色标

[themes.mine.colors]          # 全部 #RRGGBB / 0-255 / ANSI 色名
fg     = "#EAE6FF"
dim    = "#8F87B8"
faint  = "#5E5580"
accent = "#FF60FF"
```

主题只属于 TTY:非交互路径(管道/评测/测试)自动剥色,输出保持历史口径。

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
| 评测集:10 任务 + 三条判分哲学 | `internal/eval` |

## 路线与笔记

- 设计笔记(学习产物):`notes/stage-0` ~ `stage-4`
- 首个周期(spec #14,票 #15–#28)已收官于 GitHub Issues;fog 项留在 wayfinder 图 #1,按使用数据逐个毕业
