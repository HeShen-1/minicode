# cmd/minicode/AGENTS.md

`cmd/minicode` 是薄 CLI 入口与宿主装配层：Cobra 子命令路由、`-p/--print` 非交互执行、Bubble Tea v2 主屏交互宿主（`ui_host.go` -> `internal/ui`）、`inspect` / `trust` / `untrust` / `sessions` / `stats` / `eval`。

## 硬性不变量

- **双路径统一引擎**：交互 TTY（`ui_host.go`）与非交互 `-p/--print`（`print_cmd.go`）共用 `internal/runner` 与 `runtimeModel` / `loadCLIRuntime`；非 TTY 且未传 `-p` 时明确返回 exit code 2 并提示使用 `-p/--print`。
- **架构门禁（`arch_guard_test.go`）**：
  - 全部非测试 `.go` 文件严格 `<= 800` 行（零存量豁免）；本目录文件保持 `< 500` 行。
  - 核心语义包与 `internal/ui` / `bubbletea` / `bubbles` / `lipgloss` 保持零直接及传递依赖。
  - `internal/`（除 `eval`）禁直写 `os.Stdout` / `fmt.Print*`。
- **交互/终端验证**：触及 `ui_host.go` 或 `internal/ui` 时，除 `make check` 外须跑 `go test -race ./cmd/minicode/...` 并核对真实终端或 PTY 场景。
