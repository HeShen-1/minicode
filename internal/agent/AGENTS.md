# internal/agent/AGENTS.md

`internal/agent` 是 minicode 的执行心脏（主循环、工具调度、重试、续写、死循环检测与轮次收尾）。

## 硬性不变量

- **锚点红线**：`(*Agent).Run` 签名必须保持在 `agent.go` 第 85 行以内（`eval_anchor_test.go` 自动拦截，因 `self_knowledge` 评测只分页读前 90 行）。新增端口接口、辅助类型或子机制必须拆到独立文件（如 `sinks.go`、`toolexec.go`、`continuation.go`、`loopdetect.go`、`plan.go`）。
- **依赖边界**：本包不得依赖 `internal/config`、`internal/sessions`、`internal/mcp`、`internal/task`、`internal/eval`、`internal/tui*`、`internal/theme`、`internal/mdrender` 或 `cmd/`（`TestArchPackageDependencyDAG` 自动拦截）。需要上层能力时通过接口注入（如 `TurnCompactor`、sink 回调）。
- **零 stdout 污染**：禁止调用 `fmt.Print*` 或直写 `os.Stdout`（`TestArchNoDirectStdoutInInternal` 自动拦截），所有输出通过回调/sink 交给宿主。
- **历史完整性**：任何退出路径（正常结束、取消、轮次上限、死循环检测）都必须以完整的 `tool_result` 收口，不得留下悬空 `tool_call`。

## 验证要求

- 凡改动 loop 行为、prompt、工具调度、重试或收尾策略：必跑 `make check` 与 `make eval`（25/25 才算通过）。

## 刻意非目标（Deliberate non-goals）

- 默认不设硬性低轮数上限（主循环 `MaxTurns <= 0` 即不限，详见 `docs/agent-loop-limits-research.md`）。
- 不为单用户 CLI 引入重型多节点编排框架或顺手重构主循环结构；保持行为改动最小、可评测、可回归。
