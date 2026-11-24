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

[快速开始](#快速开始) · [读懂工具循环](#一次工具调用怎样完成) · [定制与 fork](#定制与-fork) · [CLI 使用参考](docs/cli-reference.md)

## 快速开始

需要 Go 1.27.0 或更高版本。逐键编辑和固定布局 TUI 可在 Linux 终端使用。克隆仓库并安装命令，确认 Go 的可执行文件目录已加入 `PATH`（通常是 `~/go/bin`）。

```sh
git clone https://github.com/HeShen-1/minicode.git
cd minicode
go install ./cmd/minicode
```

在要处理的项目中完成本地模型连接配置，然后从该目录启动 minicode。进入后可以直接提问，用 `/help` 查看命令，`/exit` 退出。 [首次运行配置](docs/cli-reference.md#配置模型)

```sh
cd /path/to/your/project
minicode
```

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

用户中断或模型调用失败也会结束这次提问；主代理默认没有轮数上限，需要护栏时在 `.minicode.toml` 写 `[agent] max_turns = <n>`，到达上限的最后一轮会停用工具并由模型给出收尾总结；子代理有独立限制。不限轮的两道兜底：最近 10 轮里同一工具调用（名 + 入参 + 输出）重复 5 次即判定死循环并停止（`[agent] loop_detection`），长任务中途每轮按阈值把历史压缩为摘要、保留最近 2 回合（`[agent] turn_compaction`）。修复是否成功，要看原命令的实际输出和相关测试结果。想跟进源码，可以从 `Agent.run` 读起，再看 `Registry.Run` 如何按名字找到工具。 [主循环](internal/agent/agent.go#L67) · [工具注册表](internal/tools/tools.go#L51)

## 定制与 fork

| 我想做什么 | 从哪里开始 |
| --- | --- |
| 写项目约定或加一条自己的 `/命令` | 在工作目录放项目指令或 Markdown 命令模板。[项目指令与自定义命令](docs/cli-reference.md#项目指令与自定义命令) |
| 让模型使用已有的外部工具 | 在项目配置中接入一个 stdio MCP 服务。[MCP 工具](docs/cli-reference.md#mcp-工具) |
| 在 fork 中加入一个原生 Go 工具 | 参考现有工具如何声明参数并执行，再把工具加入内置列表。[读文件工具](internal/tools/read.go) · [内置工具列表](cmd/minicode/main.go#L378) |
| 让某个工具也能回传图片 | 工具加 `RunRich`，返回「文本块 + `BlockImage`」，loop 会把它接到同一个 tool_result 上。[附件处理](internal/attach/attach.go) |
| 改变 agent 何时继续或结束 | 从模型响应后的分支入手，可直接追到下一轮读取的历史。[停止条件](internal/agent/agent.go#L167) |
| 改变哪些操作需要确认 | 文件与命令的判定集中在权限包。[权限决策](internal/permission/permission.go) · [命令规则](internal/permission/execute.go) |

终端按键、主题、会话恢复和配置示例见 [CLI 使用参考](docs/cli-reference.md)。

## 开发与验证

在 minicode 源码仓库运行以下检查。GitHub CI 在推送到 `main` 和提交或更新 PR 时执行同样的三项检查。 [CI 工作流](.github/workflows/ci.yml)

```sh
make build
make vet
make test
```

改动提示词、agent 循环或其他评测可见行为后，手动运行 `make eval`。这套 25 项回归包含真实模型调用，可能产生费用。 [评测规则与结果](docs/cli-reference.md#运行评测)

[产品定位](PRODUCT.md) · [仓库协作约定](AGENTS.md) · [MIT 许可证](LICENSE)
