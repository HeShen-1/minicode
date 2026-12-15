# cmd/minicode/AGENTS.md

`cmd/minicode` 是 CLI 入口、REPL/Alt-Screen 终端宿主、权限交互与三轨输出编排层。

## 硬性不变量与棘轮

- **三轨输出契约**：任何 UI、主题、输入或配置改动必须同时核对 (1) Pipe/Non-TTY/Eval 逐字节稳定（含 `plain` 基线与 `main_test.go` 断言）、(2) TTY Line-Mode 降级行为、(3) TTY Fixed Alt-Screen（含 `80×24` 窄屏与宽屏）。详见 `CODING_STANDARDS.md` 第 3 节。
- **绞杀式迁移与棘轮**（`arch_guard_test.go` 自动拦截）：
  - 新文件严禁新增包级 `statusTheme` 读取，必须经显式入参或适配器快照；老文件迁出后立即从 `legacyStatusThemeReaders` 删除以锁死成果。
  - 严禁向超过 800 行的文件追加新功能；先拆纯组件（落 `internal/tui/`）或独立状态面，降到 `<= 800` 行后立即从 `legacyOversizedFiles` 删除。
- **单一写入源与归属键**：`DECSTBM` 滚动区、账本底行、鼠标上报、光标显隐与重绘入口各保单一控制点；异步输出/候选框/子代理权限必须带归属键（`call ID` / 前缀 / `Gate` / 块 ID）。

## 重构与验证纪律

- **先纯后新**：动强耦合宿主状态面时，先提交逐字节等价的纯组件重构票，再提交功能票；单票只改一个强耦合 TUI 面。
- **交叉事件必测**：触及布局、覆盖层、并发输出或权限模态时，核对 `resize`、后台完成、`scrollback(offset>0)` 与退出覆盖层恢复四类交叉路径，并补跑针对性 `-race` 测试。
- **保护在飞资产**：不动未跟踪文件 `cmd/minicode/transcript_scroll_test.go` 及用户保留的 worktree/分支。
