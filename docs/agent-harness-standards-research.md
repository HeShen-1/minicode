# Agent Harness 开源仓库开发规范调研

调研日期：2026-12-15。结论全部取自当日各仓库默认分支的一手源码与配置文件（`AGENTS.md` / `CLAUDE.md`、`CONTRIBUTING.md`、linter 配置、`Cargo.toml` / `package.json`、`justfile` 与 `.github/workflows/`），不依赖二手解读。

## 调研对象

| 项目 | 仓库与默认分支 | 技术栈 | 规范体系定位 |
| --- | --- | --- | --- |
| **OpenCode** | [`anomalyco/opencode`](https://github.com/anomalyco/opencode) (`dev`) | TypeScript (Bun) + Rust | 根 `AGENTS.md` + 19 个包级 `AGENTS.md` + `.opencode/skills/` + 自研 `anti-slop` oxlint 插件 |
| **Pi** | [`earendil-works/pi`](https://github.com/earendil-works/pi) (`main`，原 `badlogic/pi-mono`) | TypeScript (Node) | 根 `AGENTS.md` + `.pi/skills/` + `slices.md`/`design.md` + Biome GritQL + 供应链/并发 Git 铁律 |
| **OMP (Oh My Pi)** | [`can1357/oh-my-pi`](https://github.com/can1357/oh-my-pi) (`main`) | TypeScript (Bun) + Rust N-API | 357 行详尽 `AGENTS.md` + 70+ 篇 `docs/` + KDL 策略编译 + `fallow` + 契约测试过滤器 |
| **Codex** | [`openai/codex`](https://github.com/openai/codex) (`main`) | Rust (100+ crates) + Bazel + TS | 5 个高内聚子模块 `AGENTS.md` + 35+ 条 `clippy = deny` + `clippy.toml` 架构禁令 + Dylint + Python CI 守卫 |
| **Claude Code** | [`anthropics/claude-code`](https://github.com/anthropics/claude-code) (`main`，CLI 本体闭源) | CI 工作流 / 安全 mods / 插件生态 | 40 行极简 `CLAUDE.md` 专锁 AI 进 CI 的三层纵深防御 + 元门禁自动审计 |

---

## 1. OpenCode (`anomalyco/opencode`)

一手来源：[`AGENTS.md`](https://github.com/anomalyco/opencode/blob/dev/AGENTS.md)、[`CONTRIBUTING.md`](https://github.com/anomalyco/opencode/blob/dev/CONTRIBUTING.md)、[`.oxlintrc.json`](https://github.com/anomalyco/opencode/blob/dev/.oxlintrc.json)、[`.github/pull_request_template.md`](https://github.com/anomalyco/opencode/blob/dev/.github/pull_request_template.md)。

### 核心工程规范

- **分层规范与按需 Skill**：根 `AGENTS.md`（232 行）定全局不变量；19 个子包（`packages/core`、`packages/desktop`、`packages/tui`、`packages/ai` 等）各放局部 `AGENTS.md`；测试、PR、focus-state 等细则抽进 `.opencode/skills/`（`unit-tests`、`tui-tests`、`pull-request` 等），操作前按需加载。
- **自研 `anti-slop` AST 门禁**：`.oxlintrc.json` 挂载自研 JS 插件 `anti-slop` 与 `anti-slop-effect`，对 `packages/ui/**` 在 CI 跑 `bun run lint:changed HEAD^1` 并把 warn 级直接拦红，精准禁用 AI 常见低质量模式：
  - `anti-slop/no-chained-type-assertions`、`no-widen-then-assert`、`require-safety-comment-for-type-assertion`；
  - `anti-slop/no-runtime-typeof`（禁对已有静态类型保证的内部值重复做防御性 `typeof`）；
  - `anti-slop/no-module-mocking`、`no-unknown-parameters`、`no-conditional-empty-object-spread`。
- **用 `no-restricted-globals` / `no-restricted-imports` 锁死架构逃生口**：
  - `packages/ai/src/**` 禁止裸 `fetch` 与直接导入 `HttpClient`，强制走 `RequestExecutor`（保证 HTTP 中间件/hooks 不被绕过）；
  - `packages/tui/src/**` 禁止直接导入底层 `useTerminalDimensions`/`onResize`，强制走共享单监听封装。
- **单向依赖 DAG 与生成代码纪律**：`Schema → Core / Protocol → Server`，`Client` 禁依 `Core` 或 `Server`；修改 Protocol / HttpApi 后统一运行 `bun run generate` 同步 TS 与 Rust 客户端，禁止手改生成文件。
- **代码克制与单边界校验**：
  - 未知值只在拥有它的边界校验一次，向内传强类型，不做冗余防御校验；
  - 不提前抽取一次性 helper；少 `else`、优先早返回与 `const`；禁止 import 别名和星号导入；避免不必要解构以保留上下文；
  - **反过度工程红线**：为“推测性或极低概率的并发/安全边界”引入复杂度前，必须先向用户说明具体故障模式、概率与复杂度成本并获认可，禁止静默扩张范围。
- **TUI 与特性生命周期**：
  - **语义化 Theme Token**：按语义角色（`text.feedback`、`formfield`、`action`）选 Token，严禁为视觉相近借用无关 Token；缺失角色先扩 schema 再用；
  - **TUI Storybook**：渲染真实生产组件而非视觉复制品，提供状态快捷键与 reset；
  - **Experimental API & Feature Flags**：新端点一律落 `/api/experimental/<group>/...` 并由单测双向校验；新特性/高风险改动挂 Flag（本地/dev 默认开、release 默认关），**正式发布即删除 Flag**。
- **PR 与 Issue 治理**：分支名 ≤3 词且禁斜杠前缀（如 `fix-scroll-state`）；conventional title 禁逗号拼接多 scope；`fix`/`chore`/`test` 必关联 Issue；自动化检查关闭超大多功能 PR、缺模板或 AI 废话墙（2 小时未修正自动关闭）。

---

## 2. Pi (`earendil-works/pi`)

一手来源：[`AGENTS.md`](https://github.com/earendil-works/pi/blob/main/AGENTS.md)、[`CONTRIBUTING.md`](https://github.com/earendil-works/pi/blob/main/CONTRIBUTING.md)、[`biome.json`](https://github.com/earendil-works/pi/blob/main/biome.json)、[`package.json`](https://github.com/earendil-works/pi/blob/main/package.json)。

### 核心工程规范

- **极简核心哲学**：`CONTRIBUTING.md` 开宗明义——核心保持极简，不属于核心的能力一律做扩展，连扩展 hook 点也需慎重评审以防膨胀。
- **多 Agent 并发工作的 Git 铁律**：假设同一目录同时存在多个 agent 会话修改不同文件，因此明令**严禁**：
  - `git add -A` / `git add .`、`git reset --hard`、`git checkout .`、`git clean -fd`、`git stash`、`git commit --no-verify`；
  - 只允许显式路径 `git add <path>`；审 PR 禁止 `gh pr checkout` / `git switch` 切工作树，只用 `gh pr diff`、`gh api`、`git show <ref>:<path>`。
- **类型、内存与热路径约束**：
  - 只用 Node strip-only 可擦除 TS 语法（禁 `enum`/`namespace`/参数属性）；
  - 禁止用 `"field" in x` 区分类型联合，强制带 `kind` 的 tagged union；边界外零冗余运行时类型检查；
  - **禁用 `JSON.stringify` 等序列化判等**（避免热路径无谓分配），优先引用相等或逐字段比较；
  - **缓存必须用 `WeakMap` 且配 GC 测试**，禁模块级强引用缓存；
  - 禁止硬编码快捷键，全部注册到 `TUI_KEYBINDINGS`/`APP_KEYBINDINGS`；
  - 生成文件 `models.generated.ts` 禁手改，从 `catalog/` 源重新生成。
- **自定义静态门禁与供应链安全**：
  - `biome.json` 挂载自定义 GritQL 插件 `./scripts/biome/model-type-comparison.grit`；
  - `npm run check` 串行执行 `check:pinned-deps`（直接依赖精确锁版本）、`check:runtime-deps`、`check:ts-imports`、`check:entry-graphs`、`check:install-lock:coding-agent`（生命周期脚本显式白名单）+ `tsc --noEmit`；
  - 本地/CI 安装强制 `--ignore-scripts`；pre-commit 拦截未经 `PI_ALLOW_LOCKFILE_CHANGE=1` 的 lockfile 改动。
- **垂直切片与测试纪律**：复杂子系统（如 Chord v2）按 `slices.md` + `design.md` 垂直切片推进，延期项在同一改动中登记进 `Carry-over`；回归测试必须紧邻测试注明 GitHub Issue 号；测试套用 faux provider，禁止依赖真实 API key / 付费 token。
- **开源准入门禁**：**"The One Rule: You must understand your code."** 新贡献者的 Issue 和 PR **默认自动关闭**，维护者每日人工审核并回复 `lgtmi`（放行 Issue）或 `lgtm`（放行 PR）；Issue 超一屏即过长；两次无视规范或 AI 刷屏直接永久封禁。

---

## 3. OMP / Oh My Pi (`can1357/oh-my-pi`)

一手来源：[`AGENTS.md`](https://github.com/can1357/oh-my-pi/blob/main/AGENTS.md)、[`CONTRIBUTING.md`](https://github.com/can1357/oh-my-pi/blob/main/CONTRIBUTING.md)、[`.oxlintrc.json`](https://github.com/can1357/oh-my-pi/blob/main/.oxlintrc.json)、[`.fallowrc.jsonc`](https://github.com/can1357/oh-my-pi/blob/main/.fallowrc.jsonc)、[`package.json`](https://github.com/can1357/oh-my-pi/blob/main/package.json)。

### 核心工程规范

- **声明式策略取代硬编码分支**：
  - **模型/Provider 策略全入 KDL**：`packages/catalog/src/compat/rules/*.kdl` 经 `bun run gen:compat` 编译为 `rules.json`。严禁在 TS 中写 `id.includes("claude")` 或模型名正则；同秩冲突在解析期抛 `AmbiguousOverlapError`，逼迫在 KDL 中显式声明 `priority=`；
  - **Shell 命令校验全入 Rust Builtins**：严禁在 TS 中用正则/词法匹配 bash 字符串（必漏引号、展开、变量、别名与 `xargs`/`timeout` 包装），统一在 `crates/builtins/src/<cmd>.rs` 的 `rewrite_argv` 处理展开后的真实 argv 并从 clap `Command` 派生选项元数据；
  - **Prompt 资产化**：禁止在代码内拼接 prompt，全部存静态 `.md` + Handlebars，以 `import ... with { type: "text" }` 编译期打入；
  - **单入口 Worker + Smoke Probe**：所有 Worker 复用 CLI 单入口加隐藏 argv selector，并用 `omp --smoke-test` 在源码/npm/二进制三种安装态做活体探针。
- **中央工具复用与运行态净化**：
  - 写任何 helper 前先 grep 中央工具包，**“同一能力有两套实现本身就是 bug”**；缺失能力扩展中央 helper 而非本地分叉；
  - **严禁在 TUI/RPC/Worker 路径调用 `console.*`**，强制走结构化文件日志 `logger`，保持 stdout 协议干净；
  - **TUI 全路径净化与双路径一致**：成功输出、diff、流式预览与**含文件片段的报错信息**全部过 `replaceTabs` / `truncateToWidth` / `shortenPath` / `PREVIEW_LIMITS`；流式工具预览与历史 transcript 重建共用解码控制器，修一处必核对双路径。
- **教科书级测试过滤规范（Good vs. Bad Test Filter）**：
  - 每个新增测试必须能说出**回归时外部消费者观察到的故障模式**，说不出就不加；
  - 明确列举禁止的假测试：静态回显测试（只测构造函数复制了字段）、成功透传测试、无消费者契约的文案/默认值断言、空泛断言（裸 `not.toThrow()`、非空字符串、长度增长）、跨抽象层用 mock 重复测；
  - **严禁 `source-grep` 测试**：禁止读 `.ts`/`.rs` 源码文本做 `toContain`/`toMatch` 断言——行为测可观测契约，结构约束用类型测试或 lint 规则；
  - **全套件安全（Full-Suite Safe）**：严禁全局污染的 `mock.module()` 或跨文件泄漏的环境变量修改，用局部 spy 并在 `afterEach` 恢复；
  - 工具链集成 `oxlint` + `oxfmt` + `fallow`（死代码与重复代码检测）+ `cargo-deny` + `cargo nextest`（补跑 doctest）+ `actionlint`。
- **人机协作 PR 门槛**：PR 正文**必含至少一句本人手写的话**说明改了什么及为什么（`AGENTS.md` 禁止 agent 代写）；明言“通过 `bun check` 不等于功能已验证”，必须给出实际复现或端到端交互证据；准备自己修的问题不要先开 Issue，防止内部自治机器人 `robomp` 抢单撞车。

---

## 4. Codex (`openai/codex`)

一手来源：[`docs/contributing.md`](https://github.com/openai/codex/blob/main/docs/contributing.md)、[`justfile`](https://github.com/openai/codex/blob/main/justfile)、[`codex-rs/Cargo.toml`](https://github.com/openai/codex/blob/main/codex-rs/Cargo.toml)、[`codex-rs/clippy.toml`](https://github.com/openai/codex/blob/main/codex-rs/clippy.toml)、[`.github/workflows/repo-checks.yml`](https://github.com/openai/codex/blob/main/.github/workflows/repo-checks.yml)、[`codex-rs/exec-server/src/sandbox_integrity/AGENTS.md`](https://github.com/openai/codex/blob/main/codex-rs/exec-server/src/sandbox_integrity/AGENTS.md)。

### 核心工程规范

- **极简精准的局部 `AGENTS.md`**：根部不堆巨型规则手册，仅在 5 个高复杂子模块（`tui/src/bottom_pane`、`tui/src/ui_tree`、`sandbox_integrity`、`code-mode-host`、`rollout-trace`）就近放置 `AGENTS.md`，重点写两件事：
  1. 状态机代码与模块文档同步契约（如 `chat_composer.rs` / `paste_burst.rs`）；
  2. **刻意近似（Deliberate approximation）边界**：明写本阶段有意不建模的限制，防止 agent 擅自把近似逻辑重写成臃肿的完整实现。
- **把业务与架构红线直接焊进 `clippy` 和 `Dylint`**：
  - `Cargo.toml` `[workspace.lints.clippy]` 将 35+ 条规则设为 `deny`，生产代码禁 `unwrap_used`/`expect_used`，而 `clippy.toml` 放行 `allow-unwrap-in-tests = true` / `allow-expect-in-tests = true`；
  - `await-holding-invalid-types` 禁止跨 `.await` 持有 `tokio::sync::MutexGuard`/`RwLock*Guard`；
  - **`disallowed-methods` 直接落产品与存储规范**：
    - 禁用 `ratatui::style::Color::Rgb`、`Color::Indexed`、`white`/`black`/`yellow`，强迫使用尊重用户终端主题的 ANSI 语义色；
    - 禁用直接 `sqlx::Pool::connect*` / `Connection::connect`，强迫全部走 `codex-state` SQLite shim；
  - 自研 Dylint `argument-comment-lint` 通过 Bazel 与 CI 强制执行。
- **CI 脚本化仓库守卫**（`repo-checks.yml` + 独立 workflow）：
  - `verify_tui_core_boundary.py`：硬性禁止 `codex-tui` 直接 import `codex-core`；
  - `verify_cargo_workspace_manifests.py` & `verify_bazel_clippy_lints.py`：确保 100+ crate 统一继承 workspace lint/edition 且 Cargo 与 Bazel 零漂移；
  - `blob-size-policy.yml`（配合 allowlist 禁大二进制入库）、`check-clean-worktree`（防 schema/format 漂移）、`cargo-shear`、`cargo-deny`、`codespell`。
- **单入口任务编排**：`justfile` 统一封装 `fmt`/`clippy`/`nextest`、宏基准测试与多套 schema 自动生成（`write-config-schema`、`write-app-server-schema`、`write-hooks-schema`）。
- **AI 时代激进开源治理**：`docs/contributing.md` 明确声明**不接受外部代码 PR**，只欢迎高质量 Issue、复现步骤、日志与根因分析（理由：理解问题、定方案和排优先级最难，在 Codex 协助下实现反而更直接，审外部 PR 往往比自研更耗时）。

---

## 5. Claude Code (`anthropics/claude-code`)

一手来源：[`CLAUDE.md`](https://github.com/anthropics/claude-code/blob/main/CLAUDE.md)、[`.github/egress-firewall.yaml`](https://github.com/anthropics/claude-code/blob/main/.github/egress-firewall.yaml)、[`.github/workflows/workflow-hardening.yml`](https://github.com/anthropics/claude-code/blob/main/.github/workflows/workflow-hardening.yml)、[`plugins/README.md`](https://github.com/anthropics/claude-code/blob/main/plugins/README.md)。

### 核心工程规范

- **AI 接入 CI 的三层纵深防御**（`CLAUDE.md` 全篇 40 行只聚焦这一核心风险）：
  1. **出站防火墙 Runner**：所有调用 Claude 的 job 必须使用 `runs-on: ubuntu-24.04-firewall`；
  2. **零通配符出站白名单**：`.github/egress-firewall.yaml` 强制 `mode: enforce`，禁用 `*` 通配符，每个域名必须附注释标明使用方；
  3. **最小权限 + `--permission-mode auto`**：统一传 `--permission-mode auto`，仅放行必需工具并保留 `--disallowedTools`，`permissions:` 块最小化，严禁在日志打印 token/env。
- **元门禁（Guard the Guardrail）**：`.github/workflows/workflow-hardening.yml` 运行 `.github/scripts/check_workflow_hardening.py` 扫描所有 workflow，破坏上述保护即失败；确需豁免必须写进显式豁免表并附理由，禁止静默绕过。
- **自动化运维与插件解耦**：仓库内沉淀 `.claude/commands/`（`commit-push-pr`、`dedupe`、`triage-issue`）与安全 `mods/`（`agents-md`、`sec-default`、`hipaa-default`），插件开发解耦到独立仓 `anthropics/claude-plugins-official`。

---

## 6. 横向共性总结

| 维度 | 行业收敛共识 | 代表做法 |
| --- | --- | --- |
| **规范分层** | 根文档短（常驻上下文预算有限），按目录放局部 `AGENTS.md`，细则走按需加载指针 | OpenCode (1+19 `AGENTS.md` + skills)、Codex (5 个局部 `AGENTS.md`)、Claude Code (40 行 `CLAUDE.md`) |
| **机械优先** | 凡能用 AST / 编译器 / 依赖图拦截的红线绝不留在文档里靠人眼 | Codex (`clippy.toml` + `verify_tui_core_boundary.py`)、OpenCode (`anti-slop` oxlint)、Pi (GritQL + `check:*`) |
| **反 AI Slop** | 只在信任边界校验一次；禁无意义防御代码、禁提前抽一次性 helper、禁静默为假想边界加复杂度 | OpenCode、Pi、OMP 三家高度一致 |
| **测试哲学** | 只测外部可观测契约与具体故障模式；禁静态回显/空泛断言、禁 `source-grep`、禁全局污染 mock | OMP (Good/Bad Test Filter + 禁 `source-grep`)、OpenCode (禁 mock + 测真实实现) |
| **生成与边界** | 真值源与生成产物单向流动；数据层与渲染层/UI 层硬隔离；stdout 协议零污染 | OpenCode (DAG)、Codex (TUI 禁连 Core)、OMP (禁 `console.*`、KDL 真值) |
| **协作安全** | 假设多 Agent 并发与不可信自动化：显式路径 Git、供应链白名单、大文件/密钥拦截、CI 出站防火墙 | Pi (并发 Git 红线 + `--ignore-scripts`)、Claude Code (三层 CI 防御)、Codex (`blob-size-policy`) |

---

## 7. 对 `minicode` 的规范升级决议（2026-12-15）

对照 `minicode` 已有基础设施（`make check`、800 行棘轮、ADR-0001 纯函数门禁、`statusTheme` 读者棘轮、`self_knowledge` 行号锚点、主题规格令牌比对、`CODING_STANDARDS.md` 五条评审防线），识别出 4 类高价值补强并同次落地：

1. **升级机械门禁（AST 化）**：
   - 在 `cmd/minicode/arch_guard_test.go` 新增 `TestArchPackageDependencyDAG`（借鉴 OpenCode DAG + Codex `verify_tui_core_boundary.py`）：禁止任何 `internal/**` 导入 `cmd/`；禁止核心数据/业务包（`agent`/`tools`/`llm`/`history`/`sessions`/`permission`/`task`/`mcp`/`attach`/`todos`/`diff`/`textcut`）导入渲染/UI 包（`internal/tui*`/`internal/theme`/`internal/mdrender`/`lipgloss`），把「语义数据与渲染边界分离」从人工评审升级为自动拦截；锁定 `internal/agent` 不依赖 `config`/`sessions`/`mcp`/`task`/`eval` 等上层编排包。
   - 在 `cmd/minicode/arch_guard_test.go` 新增 `TestArchNoDirectStdoutInInternal`（借鉴 OMP 禁 `console.*`）：禁止 `internal/`（除 `internal/eval`）非测试代码直接调用 `fmt.Print*` 或引用 `os.Stdout`，守死三轨输出契约。
   - 在 `internal/tui/arch_test.go` 新增 `TestArchNoHardcodedColorLiterals`（借鉴 Codex `clippy.toml` 禁硬编码色 + OpenCode 语义 Token）：禁止 `internal/tui/**` 向 `lipgloss.Color(...)` 传入字符串字面量，强制经由 `theme.Theme` 语义令牌。
2. **补强本地提交安全闸门**：
   - 在 `.githooks/pre-commit` 增加暂存区门禁（借鉴 Codex `blob-size-policy` 与 Pi 安全纪律）：拦截误暂存 `secret.env`/`.env*` 密钥文件，拦截 >1 MiB 二进制大文件（如根目录编译产物），避免污损 git 历史。
3. **建立“根简 + 局部就近 + 评审分层”文档结构**：
   - 保持根 `AGENTS.md` 精炼 standing orders，补充多 Agent/worktree 并发 Git 红线（借鉴 Pi）、变更验证与克制纪律（借鉴 OpenCode/OMP）及精准子目录上下文指针；
   - 为三个最高风险/高频返工子系统设立极短局部 `AGENTS.md`（借鉴 Codex & OpenCode）：`internal/agent/AGENTS.md`、`internal/tui/AGENTS.md`、`cmd/minicode/AGENTS.md`，写清各自不变量与**刻意非目标（Deliberate non-goals）**；
   - 在 `CODING_STANDARDS.md` 增补「反 AI 废话与单边界校验」「契约优先测试过滤器（含禁 `source-grep` 与全套件安全）」两节，让评审标准覆盖代码质量与测试质量双面。
4. **验证口径收紧**：
   - 明确 `make check` 全绿是底线而非充分条件：涉及交互/TUI/终端渲染改动需说明具体验证场景，涉及 prompt/loop/评测行为必须跑通 `make eval`（25/25）。
