# AGENTS.md

minicode:个人 CLI code agent。Go 单模块:`cmd/` + `internal/`。代码导读见 [README.md](README.md);产品档案与原则见 [PRODUCT.md](PRODUCT.md)。

本文件是 standing orders:每条 1–3 行,细节归归属文档,不在本文件展开。

## 命令纪律

- 构建/测试:`go build ./... && go test ./...`(等价 `make build` / `make test`);可以不经请示直接跑——前提是 `--mode work` 启动且 `.minicode.toml [permissions].allow_commands` 含 `go build` / `go test`(本机已配)。default 档一律逐问,与 allow 规则无关;default 档按 `a` 只在本会话内记住同一条命令(不写配置,模态与 transcript 都会提示切 work)。
- 改了 prompt、agent loop 或任何评测可见行为 → 必跑 `make eval`(25 任务回归,25/25 才算过)。见 [README.md](README.md)。
- 交付时 build / vet / test 全绿;不带着红走。

## 环境事实

- 密钥只在环境变量 / secret.env(已 gitignore):不进代码、不进日志、不进 git 历史。
- 沙箱根 = 启动目录(`MINI_AGENT_DIR` 可覆盖),工具读写圈死其中。
- 单用户、GLM 中转是产品前提;评测与管道是非 TTY 路径,零终端假设。

## 风格

- 注释用中文、讲 why(决策出处:issue / ADR / 规格页);代码与 commit 用英文。
- commit:conventional `type(scope): summary`,尾部括注关联 issue,如 `feat(theme): ... (#32)`。

## 架构不变量

- 配置即产品:新功能必须带配置口;能进 `.minicode.toml` 的不硬编码;未知字段/非法值点名报错,绝不静默吞。见 [PRODUCT.md](PRODUCT.md) Product Principles。
- 非交互确定性:管道/评测/测试输出逐字节稳定;TTY 专属样式必须经降级出口,plain 主题 = 既定基线(2026-11-20 v3 波次起:提示符 `> `、权限问句由问询端负责显示——非 TTY 不打印 `[确认]` 三段式;以 main_test.go 的字节断言为准,此后不得再动)。
- `internal/agent` 是心脏:改 loop 行为必须带 eval 回归与测试,不顺手重构。
- 模块规模:单文件目标 <500 行;超过 800 行的文件不再加新功能——先拆新模块再继续(新配置进 `internal/config/` 主题新文件,如 ui.go;TUI 状态面按 `box_state/linesource_perm/exitguard` 的拆法)。

## 可验证性

- 行为改动带测试;渲染/输出改动保持既有断言绿(尤其 plain 逐字节契约)。
- 主题外观真值规格是 [.claude/tui-preview.html](.claude/tui-preview.html):改主题先对规格,规格变了先改规格。

## Agent skills

### Issue tracker

GitHub Issues(HeShen-1/minicode,`gh` CLI;wayfinder 图 = issue #1)。See `docs/agents/issue-tracker.md`.

### Triage labels

默认五件套:needs-triage / needs-info / ready-for-agent / ready-for-human / wontfix。See `docs/agents/triage-labels.md`.

### Domain docs

single-context:根 `CONTEXT.md` + `docs/adr/`,由 /domain-modeling 懒创建。See `docs/agents/domain.md`.
