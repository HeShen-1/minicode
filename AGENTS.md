# AGENTS.md

minicode:个人 CLI code agent。Go 单模块:`cmd/` + `internal/`。代码导读见 [README.md](README.md);产品档案与原则见 [PRODUCT.md](PRODUCT.md);重塑架构与 M0–M3 执行蓝图见 [docs/redesign-blueprint.md](docs/redesign-blueprint.md);规范演进调研见 [docs/agent-harness-standards-research.md](docs/agent-harness-standards-research.md)。

本文件是 standing orders:每条 1–3 行,细节归归属文档,不在本文件展开。

## 局部规范指针(按修改区域必读)

- 改 `internal/agent/`(主循环、工具执行、重试、续写、死循环检测) → 先读 [internal/agent/AGENTS.md](internal/agent/AGENTS.md)。
- 改 `cmd/minicode/`（CLI 路由、主屏交互宿主、非交互输出）→ 先读 [cmd/minicode/AGENTS.md](cmd/minicode/AGENTS.md)。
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

- 密钥通过环境变量名或受保护凭据提供,TOML 配置不落明文密钥;不进代码、不进日志、不进 git 历史(`.githooks/pre-commit` 自动拦截误暂存密钥与 >1 MiB 大文件)。
- 工作区根 = 启动目录(`MINI_AGENT_DIR` 可覆盖),文件工具读写圈死其中(命令执行为 `sh -c`,不得假称沙箱);全局配置在 `~/.config/minicode/`,会话日志在 `~/.minicode/sessions/`。
- 支持单用户与多模型协议（`anthropic` / `openai-compat`）。非交互入口统一为 `-p/--print`，交互入口要求 TTY。

## 风格与克制

- 注释用中文、讲 why(决策出处:issue / ADR / 规格页);代码与 commit 用英文。
- commit:conventional `type(scope): summary`,尾部括注关联 issue,如 `feat(theme): ... (#32)`。
- 只在信任边界校验一次、优先复用中央工具包、不提前拆一次性 helper;为推测性或极低概率边界引入复杂度前,先说明故障模式与成本获认可。

## 架构不变量

- 配置与信任边界:全局配置优先,项目级 `.minicode.toml` 仅作可选覆盖;未经信任的项目配置默认只能收紧权限,禁止私自改 API 端点、放宽权限或自启 MCP;未知字段/非法值点名报错,绝不静默吞。见 [PRODUCT.md](PRODUCT.md)。
- 公开透明与事件单一事实源:执行时留证,同一条结构化事件流同时支撑 UI 展示、会话回放与 `inspect` 核查(不造第二套日志或全屏查看器)。
- `internal/*` 禁止依赖 `cmd/`。核心数据与业务包（名单由 `TestArchCoreTransitiveUIDependencies` 维护）禁止直接或传递依赖 `internal/ui`、Bubble Tea、Bubbles 和 Lip Gloss。`internal/`（除 `eval`）禁止直写 `os.Stdout` 或 `fmt.Print*`。
- `internal/agent` 是心脏:不依赖 `config`/`sessions`/`mcp`/`task`/`eval` 等上层编排包;改 loop 行为必须带 eval 回归与测试,不顺手重构。
- 单文件目标为 `<500` 行，`cmd/minicode/` 与 `internal/ui/` 包含测试在内均须满足。全库非测试 Go 文件上限为 800 行，零存量豁免。主屏宿主与 UI 的分项预算见 [重塑蓝图](docs/redesign-blueprint.md#2-模块去留清单与分项代码预算)。

## 可验证性

- 行为改动带契约测试(禁 `source-grep` 文本断言);非交互与主屏验收按 [docs/redesign-blueprint.md](docs/redesign-blueprint.md) 执行。
- 持续运行包依赖 DAG、核心/UI 传递依赖隔离、`internal/` 零直写 stdout 和单文件 800 行门禁。保留 `self_knowledge` 第 85 行锚点，直到显式更换夹具。

## Agent skills

### Issue tracker

GitHub Issues(HeShen-1/minicode,`gh` CLI;wayfinder 图 = issue #1)。See `docs/agents/issue-tracker.md`.

### Triage labels

默认五件套:needs-triage / needs-info / ready-for-agent / ready-for-human / wontfix。See `docs/agents/triage-labels.md`.

### Domain docs

single-context:根 `CONTEXT.md` + `docs/adr/`,由 /domain-modeling 懒创建。See `docs/agents/domain.md`.
