# AGENTS.md

minicode:个人 CLI code agent。Go 单模块:`cmd/` + `internal/`。代码导读见 [README.md](README.md);产品档案与原则见 [PRODUCT.md](PRODUCT.md);规范演进调研见 [docs/agent-harness-standards-research.md](docs/agent-harness-standards-research.md)。

本文件是 standing orders:每条 1–3 行,细节归归属文档,不在本文件展开。

## 局部规范指针(按修改区域必读)

- 改 `internal/agent/`(主循环、工具执行、重试、续写、死循环检测) → 先读 [internal/agent/AGENTS.md](internal/agent/AGENTS.md)。
- 改 `internal/tui/`(纯函数组件、ANSI/宽字符、主题渲染) → 先读 [internal/tui/AGENTS.md](internal/tui/AGENTS.md)。
- 改 `cmd/minicode/`(REPL 宿主、三轨输出、覆盖层、状态迁移) → 先读 [cmd/minicode/AGENTS.md](cmd/minicode/AGENTS.md)。
- 代码评审与合流前 → 必读 [CODING_STANDARDS.md](CODING_STANDARDS.md)。

## 命令与验证纪律

- 构建/门禁:`make check`(或 `go build ./... && go test ./...`);可不经请示直接跑——前提是 `--mode work` 启动且 `.minicode.toml [permissions].allow_commands` 含对应命令(本机已配)。default 档一律逐问,按 `a` 只在本会话内记住同一条命令(不写配置)。首次检出建议执行 `make hooks` 启用 `.githooks/pre-commit`。
- 改了 prompt、agent loop 或任何评测可见行为 → 必跑 `make eval`(25 任务回归,25/25 才算过)。见 [README.md](README.md)。
- 交付时 `make check` 全绿(`gofmt` / build / vet / test / `internal` race),不带着红走。`make check` 是底线而非充分条件:涉及交互/UI/终端渲染改动,交付说明须给出实际场景验证结果。

## Git 与多 Agent 并发安全

- 多会话或 worktree 可能同时在仓库内修改不同文件:只暂存与提交本次会话改动的文件,使用显式路径 `git add <path>` 并先核对 `git status`。
- 严禁运行破坏他人改动或绕过门禁的命令:`git add -A`、`git add .`、`git reset --hard`、`git checkout .`、`git clean -fd`、`git stash`、`git commit --no-verify`、强推。
- 评审 PR 用只读命令(`gh pr view`/`gh pr diff`/`git show <ref>:<path>`),未经明确要求不切换工作树分支。

## 环境事实

- 密钥只在环境变量 / `secret.env`(已 gitignore):不进代码、不进日志、不进 git 历史(`.githooks/pre-commit` 自动拦截误暂存密钥与 >1 MiB 大文件)。
- 沙箱根 = 启动目录(`MINI_AGENT_DIR` 可覆盖),工具读写圈死其中。
- 单用户、GLM 中转是产品前提;评测与管道是非 TTY 路径,零终端假设。

## 风格与克制

- 注释用中文、讲 why(决策出处:issue / ADR / 规格页);代码与 commit 用英文。
- commit:conventional `type(scope): summary`,尾部括注关联 issue,如 `feat(theme): ... (#32)`。
- 只在信任边界校验一次、优先复用中央工具包、不提前拆一次性 helper;为推测性或极低概率边界引入复杂度前,先说明故障模式与成本获认可。

## 架构不变量

- 配置即产品:新功能必须带配置口;能进 `.minicode.toml` 的不硬编码;未知字段/非法值点名报错,绝不静默吞。见 [PRODUCT.md](PRODUCT.md) Product Principles。
- 非交互确定性:管道/评测/测试输出逐字节稳定;TTY 专属样式必须经降级出口,plain 主题 = 既定基线(2026-11-20 v3 波次起:提示符 `> `、权限问句由问询端负责显示——非 TTY 不打印 `[确认]` 三段式;以 `main_test.go` 的字节断言为准,此后不得再动)。
- 依赖方向与边界:`internal/*` 禁依 `cmd/`;核心数据/业务包(`agent`/`tools`/`llm`/`history`/`sessions`/`permission`/`task`/`mcp`)禁依渲染/UI 包(`internal/tui*`/`internal/theme`/`internal/mdrender`/`lipgloss`);`internal/`(除 `eval`)禁止直写 `os.Stdout` / `fmt.Print*`。
- `internal/agent` 是心脏:不依赖 `config`/`sessions`/`mcp`/`task`/`eval` 等上层编排包;改 loop 行为必须带 eval 回归与测试,不顺手重构。
- 模块规模:单文件目标 <500 行;超过 800 行的文件不再加新功能——先拆新模块再继续(新配置进 `internal/config/` 主题新文件,如 `ui.go`;TUI 状态面按 `box_state/linesource_perm/exitguard` 的拆法)。

## 可验证性

- 行为改动带契约测试(禁 `source-grep` 文本断言);渲染/输出改动保持既有断言绿(尤其 plain 逐字节契约)。
- 已固化进 `go test ./...` 自动拦截的红线:ADR-0001 纯函数边界与零硬编码颜色字面量、包依赖 DAG 与语义/UI 隔离、`internal/` 零直写 stdout、单文件 800 行棘轮、`statusTheme` 读者棘轮、`self_knowledge` 第 85 行锚点、主题规格令牌比对。
- 主题外观真值规格是 [.claude/tui-preview.html](.claude/tui-preview.html):改主题先对规格,规格变了先改规格。

## Agent skills

### Issue tracker

GitHub Issues(HeShen-1/minicode,`gh` CLI;wayfinder 图 = issue #1)。See `docs/agents/issue-tracker.md`.

### Triage labels

默认五件套:needs-triage / needs-info / ready-for-agent / ready-for-human / wontfix。See `docs/agents/triage-labels.md`.

### Domain docs

single-context:根 `CONTEXT.md` + `docs/adr/`,由 /domain-modeling 懒创建。See `docs/agents/domain.md`.
