# internal/tui/AGENTS.md

`internal/tui` 及其叶子子包承载所有已迁移的纯函数 TUI 渲染组件（ADR-0001，见 [docs/adr/0001-tui-components-are-pure-functions.md](../../docs/adr/0001-tui-components-are-pure-functions.md)）。

## 硬性不变量（`arch_test.go` 自动拦截）

- **纯函数签名**：组件一律是「显式快照入参 → `[]string` 行切片」，零包级 `var` 状态，零 IO（禁导入 `os`/`io`/`net`/`net/http`/`os/exec`）。
- **严格依赖隔离**：禁止依赖上层业务包（`agent`/`config`/`eval`/`llm`/`mcp`/`sessions`/`task`/`tools`/`cmd`）；叶子子包（`diffrender`/`statusbar`/`tailbox`/`toolcard`/`welcome`）之间互不依赖，共享 ANSI/宽度/链接助手一律上提至根包 `internal/tui`。
- **语义主题令牌**：禁止向 `lipgloss.Color(...)` 传入硬编码颜色字面量（`TestArchNoHardcodedColorLiterals` 自动拦截）；所有色值必须来自 `theme.Theme` 语义字段。

## 渲染与文本纪律

- 普通纯文本按符文截断走 `internal/textcut.Cut`；含 ANSI/OSC 8 的行宽裁剪走 `internal/tui.FitHeadANSI`（确保在切点闭合未完结的 OSC 8 链接）。
- 渲染空片段前先跳过，避免向空文本套 SGR 阻断尾部修剪；成功输出、diff、预览与含文件片段的报错信息全部净化。
- 外观变更先改真值规格 `.claude/tui-preview.html`，再改 `internal/theme` 与组件实现。

## 刻意非目标（Deliberate non-goals）

- 不在 `internal/tui` 中引入有状态组件实例或全局服务定位器；宿主状态与生命周期留在 `cmd/minicode`。
- 不在缺乏闪烁或字节量证据前顺手引入差量帧宿主（如 ultraviolet），见 ADR-0001。
