# Product

<!-- impeccable:product-schema 1 -->

## Platform

terminal CLI(行式 REPL,Go 单模块;无 web / 移动端)

## Users

- 主用户:river(Go 后端 / 基础设施工程师)——终端里的个人 code agent,单用户。
- 次要受众:作品集评审(大厂社招面试官)与开源社区使用者。定位:**作品集 + 开源项目**,自用顺带。

## Product Purpose

minicode 是跑在终端里的个人 CLI code agent:问答、读写文件、跑命令、多轮工具循环、
会话记录与恢复、权限门控、用量统计。成功标准:**一个真正可用的 agent/harness,
agent 该有的内容做全做稳**;作品集含金量与日常好用随之自然达成,不单独追求。

## Positioning

- 极小可读:每个 internal/ 包一口气能读完,工程决策落在注释与 issue 里(可讲、可审计)。
- 配置即产品:一切行为可配置、可扩展,不是硬编码黑盒(见 Product Principles)。
- 模型后端中立:provider 路由(anthropic / openai-compat),默认 GLM 中转;单用户私有部署心态。

## Operating Context

- 工作目录即沙箱根(BaseDir);密钥只进环境变量 / secret.env,永不落盘、永不进 git。
- 交互形态:cbreak 行式 REPL(Shift+Tab 换权限档、/ 内置命令、bracketed paste);
  非交互路径(管道 / 评测 / 测试)输出逐字节稳定,无 TTY 假设。
- 会话 = append-only JSONL 事件流,逐事件 fsync;resume 重建对话,不重跑工具副作用。
- 评测:eval 25 任务回归集,改 prompt / 代码后必跑;默认档文案变更需保持口径。

## Capabilities and Constraints

- 工具:read / write / edit(read-before-edit)/ run_command / glob / grep + task 子代理(禁嵌套)。
- 权限四档 default / work / plan / yolo;规则进 `.minicode.toml` `[permissions]`。
- provider 路由 `.minicode.toml` `[provider.*]`,密钥只以环境变量名出现。
- 主题系统(2026-11-17 起):内置 plain / phosphor / paperwhite / spectrum;
  用户可在 `[theme.*]` 覆盖内置或派生新主题,`/theme` 热切;一切颜色与提示语皆令牌。
- 约束:Go 单模块;依赖面克制(lipgloss / cobra / toml / anthropic-sdk);
  未知配置字段与非法值显式报错,绝不静默吞。

## Brand Commitments

- 名字 minicode;CLI 输出中文,代码与 commit 英文。
- 三套个性主题的世界观以 `.claude/tui-preview.html` 规格页为准(磷光 CRT / 纸白印刷 / 光谱全彩)。

## Product Principles

1. **配置即产品**:每个功能都带配置口;能写进 `.minicode.toml` 的不做硬编码;未知字段报错不吞。
2. **小而可读**:包小、注释讲 why、决策有 issue;结构可审计 = 面试可讲。
3. **非交互确定性**:管道 / 评测路径输出稳定;主题与样式只属于 TTY,降级自动剥色。
4. **安全默认**:密钥不落盘;权限门 fail-safe;判定与写操作进会话事件流,可审计。
5. **agent 完备优先**:先补齐 harness 该有的(会话 / 权限 / 评测 / 子代理 / 统计),再谈炫。

## Evidence on Hand

- README.md(代码导读)、AGENTS.md(agent 协作约定)、docs/agents/(issue / label / domain 约定)。
- eval 25 任务集(internal/eval)与真实会话 JSONL 数据。
- TUI 三主题全量设计规格:`.claude/tui-preview.html`(2026-11-17:色板 / 字符 / 动效 / 落地要点)。
