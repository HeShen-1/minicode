<h1 align="center">
  <img src="docs/assets/minicode.svg" width="720" alt="minicode">
</h1>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27.0-007D9C?logo=go&amp;logoColor=white" alt="Go 1.27.0 或更高版本"></a>
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/badge/CI-build%20%C2%B7%20vet%20%C2%B7%20test-36465B?logo=githubactions&amp;logoColor=white" alt="CI 检查项 · 构建、静态检查、测试"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-466E4B" alt="MIT 许可证"></a>
</p>

<p align="center">
  <strong>简体中文</strong> · <a href="README.en.md" lang="en">English</a>
</p>

minicode 是一个用 Go 实现的终端编程助手。你可以在自己的仓库里用它读代码、修 bug、跑测试，也可以顺着同一次任务看懂 agent 如何使用工具，再 fork 出适合自己的版本。

[快速开始](#快速开始) · [核心能力](#核心能力) · [源码导读](#源码导读) · [定制与 fork](#定制与-fork) · [CLI 使用参考](docs/cli-reference.md)

## 快速开始

需要 Go 1.27.0 或更高版本。克隆仓库并安装命令，确认 Go 的可执行文件目录已加入 `PATH`（通常是 `~/go/bin`）。

```sh
git clone https://github.com/HeShen-1/minicode.git
cd minicode
go install ./cmd/minicode
```

运行 `minicode setup` 选择模型供应商。向导把默认供应商、模型和密钥环境变量名写入 `~/.config/minicode/config.toml`，密钥值由当前 shell 提供。交互终端首次启动时，若全局配置和已识别的密钥环境变量都缺失，也会提供可跳过的向导。[模型配置](docs/cli-reference.md#配置模型)

进入项目后，可用 `minicode trust` 允许该项目的 `.minicode.toml` 提供完整覆盖。用 `minicode` 启动，或用 `minicode --lang zh` 指定中文界面。交互中用 `/help` 查看命令，`/exit` 退出。

```sh
minicode setup
cd /path/to/your/project
minicode trust
minicode
minicode --lang zh
```

脚本用 `-p` 执行单次提问，或用 `--print -` 从标准输入读取多行提问。最终回答写到 stdout，诊断写到 stderr。任务结束后，可查看当前项目最近一次会话的审计记录。

```sh
minicode -p "概括这个项目的测试入口"
cat task.txt | minicode --print -
minicode inspect --latest
```

## 核心能力

- **主屏流式 TUI**。Bubble Tea v2 在终端主屏流式显示回答和思考预览，完成的输出进入原生回滚区。`/` 菜单对齐显示命令和说明，`@file:L1-L2` 引用文件行范围，编辑工具展示红绿行内 diff。
- **显式图片附件**。`Ctrl+V` 或 `/paste` 读取剪贴板图片，`/attach <path>` 读取工作区内图片。加载受超时、字节与解码像素护栏约束，发送前可用 `/attach rm <n>` 移除或用 `/attach clear` 清空。全局 `[attachments]` 可配置开关、大小和缩放等选项。
- **四态权限**。审批提供 `Deny`、`Once`、`Session`、`Always`，可记忆范围由操作类型和规则决定。未经信任的项目只能在允许的范围内收紧权限。
- **可核查会话**。`inspect` 查看模型请求、压缩、工具授权与用量证据。`~/.minicode/sessions/` 用规范工作区路径的哈希隔离项目，并将大图片保存为会话记录引用的私有旁路文件。
- **网络读取**。`web_fetch` 默认关闭，可在全局配置中开启并使用独立网络权限。按 OWASP SSRF 防护原则校验目标地址、DNS 结果、实际连接和重定向，并限制超时与响应大小。网页正文作为不可信数据处理。

## 给它一个任务

把这段**提问示例**里的 `./bin/mycli status | cat` 和预期输出换成自己项目的复现条件，再交给 minicode。

```text
运行 ./bin/mycli status | cat 时，标准输出多了一个空行。
预期只有一行 ready，末尾有一个换行符。

请先复现问题，定位这行输出来自哪里，做最小修改，并给我看 diff。
最后重跑原命令和相关测试，分别给出实际输出和测试结果。
```

## 一次工具调用怎样完成

假设模型在上面的任务里先请求 `run_command`。minicode 根据权限规则处理这个请求，把命令输出或拒绝原因连同调用 ID 写入对话历史。下一次调用模型时，这段历史也会传过去，模型才有依据选择读哪个文件、申请编辑，或给出答复。

```text
历史从用户的任务开始
重复直到模型完成答复
    把系统指令、工具清单和对话历史发给模型
    把模型的答复和工具请求加入历史
    如果这轮没有工具请求，返回答复
    依次处理工具请求，将各自的结果按调用 ID 合成一条消息，追加到历史
```

用户中断或模型调用失败也会结束这次提问。主代理默认没有轮数上限，可通过 `[agent] max_turns` 设定上限。工具调用重复检测与回合间压缩分别由 `[agent] loop_detection` 和 `[agent] turn_compaction` 控制。

## 源码导读

1. `cmd/minicode/` 解析参数和配置，将交互 TTY 与 `--print` 接到同一运行引擎。[CLI 入口](cmd/minicode/main.go) · [交互宿主](cmd/minicode/ui_host.go)
2. `internal/runner/` 装配模型、权限、工具和会话，运行一次用户回合并发布结构化事件。[回合引擎](internal/runner/engine.go)
3. `internal/agent` 的 `Agent.Run` 推进模型和工具循环，由 `internal/tools/` 的注册表分派调用并返回结果。[主循环](internal/agent/agent.go) · [工具注册表](internal/tools/tools.go)
4. `internal/sessions/` 保存可回放的会话与审计事件，供续聊和 `inspect` 读取。[记录器](internal/sessions/recorder.go)
5. `internal/ui/` 消费 Runner 的事件，在主屏渲染流式内容、工具结果和审批交互。[主屏入口](internal/ui/run.go)

## 定制与 fork

| 我想做什么 | 从哪里开始 |
| --- | --- |
| 写项目约定或加一条自己的 `/命令` | 在工作目录放项目指令或 Markdown 命令模板。[项目指令与自定义命令](docs/cli-reference.md#项目指令与自定义命令) |
| 让模型使用已有的外部工具 | 在全局配置或受信任的项目配置中接入 stdio MCP 服务。[MCP 工具](docs/cli-reference.md#mcp-工具) |
| 在 fork 中加入一个原生 Go 工具 | 参考现有工具如何声明参数并执行，再把工具加入 Runner 的注册表。[读文件工具](internal/tools/read.go) · [工具装配](internal/runner/tools.go) |
| 让某个工具也能回传图片 | 工具加 `RunRich`，返回「文本块 + `BlockImage`」，loop 会把它接到同一个 tool_result 上。[附件处理](internal/attach/attach.go) |
| 改变 agent 何时继续或结束 | 从模型响应后的分支入手，可直接追到下一轮读取的历史。[主循环](internal/agent/agent.go) |
| 改变哪些操作需要确认 | 文件与命令的判定集中在权限包。[权限决策](internal/permission/permission.go) · [命令规则](internal/permission/execute.go) |

终端按键、会话恢复和配置示例见 [CLI 使用参考](docs/cli-reference.md)。

## 开发与验证

本地交付运行 `make check`，覆盖格式、构建、vet、全量测试和 `internal/` 竞态检测。涉及交互宿主或 UI 时，补跑 CLI 竞态测试并核对实际终端或 PTY 场景。

```sh
make check
go test -race ./cmd/minicode/...
```

改动提示词、agent 循环或其他评测可见行为后，手动运行 `make eval`。这套 25 项回归包含真实模型调用，可能产生费用。 [评测规则与结果](docs/cli-reference.md#运行评测)

[产品定位](PRODUCT.md) · [仓库协作约定](AGENTS.md) · [MIT 许可证](LICENSE)
