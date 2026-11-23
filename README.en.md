<h1 align="center">
  <img src="docs/assets/minicode.svg" width="720" alt="minicode">
</h1>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27.0-007D9C?logo=go&amp;logoColor=white" alt="Go 1.27.0 or later"></a>
  <a href=".github/workflows/ci.yml"><img src="https://img.shields.io/badge/CI-build%20%C2%B7%20vet%20%C2%B7%20test-36465B?logo=githubactions&amp;logoColor=white" alt="CI checks — build, vet, and test"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-466E4B" alt="MIT license"></a>
</p>

<p align="center">
  <a href="README.md" lang="zh-Hans">简体中文</a> · <strong>English</strong>
</p>

minicode is a terminal coding agent written in Go. Use it to read code, fix bugs, and run tests in your own repository. Follow a single task through the tool loop to learn how the agent works, then fork it to build your own coding assistant.

[Quick start](#quick-start) · [How the tool loop works](#how-the-tool-loop-works) · [Customize and fork](#customize-and-fork) · [CLI reference (Chinese)](docs/cli-reference.md)

## Quick start

You need Go 1.27.0 or later. Linux terminals support keyboard-driven editing and the fixed-layout TUI. Clone the repository and install the command. Make sure Go’s binary directory (usually `~/go/bin`) is on your `PATH`.

```sh
git clone https://github.com/HeShen-1/minicode.git
cd minicode
go install ./cmd/minicode
```

Set up model access for the project you want to work on, then start minicode from that directory. Type a request, use `/help` to list commands, or `/exit` to quit. [Local setup (Chinese)](docs/cli-reference.md#配置模型)

```sh
cd /path/to/your/project
minicode
```

## Give it a task

Adapt this **example prompt** to your project by replacing `./bin/mycli status | cat` and the expected output.

```text
Running ./bin/mycli status | cat prints an extra blank line to stdout.
I expect a single line containing ready, followed by one newline.

Reproduce the problem, find where the extra line comes from, and make the smallest fix.
Show me the diff. Then rerun the original command and the relevant tests, and report the output of each.
```

## How the tool loop works

Suppose the model first requests `run_command` for the example above. minicode checks the request against its permission rules. It records the command output or the reason for denial in the conversation history, paired with the tool call ID. The model receives that history on its next call and can use the result to choose a file to read, request an edit, or answer the user.

```text
Start the history with the user's request
Repeat until the model finishes its answer
    Send the system instructions, available tools, and history to the model
    Append the reply, including any tool requests, to the history
    If the model requested no tools, return its answer
    Process each tool request in order
    Append all results in one message, each paired with its call ID
```

A user interrupt or a model error can also end the run. The main agent has no default turn limit; set `[agent] max_turns = <n>` in `.minicode.toml` to add a cap. On the final turn the tools are disabled and the model writes a wrap-up summary. Subagents have a separate limit. To check whether the fix worked, look at the output of the original command and the relevant tests. Start reading at `Agent.run`, then follow `Registry.Run` to see how it finds a tool by name. [Agent loop](internal/agent/agent.go#L67) · [Tool registry](internal/tools/tools.go#L51)

## Customize and fork

| What you want to change | Where to start |
| --- | --- |
| Add project instructions or a `/command` | Put instructions or a Markdown command template in the working directory. [Project instructions and custom commands](docs/cli-reference.md#项目指令与自定义命令) |
| Connect an existing tool | Configure a stdio MCP server for the project. [MCP tools](docs/cli-reference.md#mcp-工具) |
| Add a native Go tool to your fork | Use an existing tool as a guide to declaring parameters and running the operation, then add yours to the built-in tool list. [Read-file tool](internal/tools/read.go) · [Built-in tool list](cmd/minicode/main.go#L378) |
| Change when the agent continues or stops | Follow the branch that checks the model response, then trace which messages reach the next turn. [Stopping condition](internal/agent/agent.go#L166) |
| Change which actions need approval | The permission package handles file and shell command decisions. [Permission decisions](internal/permission/permission.go) · [Command rules](internal/permission/execute.go) |

For key bindings, themes, session recovery, and configuration examples, see the [CLI reference (Chinese)](docs/cli-reference.md).

## Development and checks

Run these checks from the minicode source repository. GitHub CI runs the same checks on pushes to `main` and on pull requests. [CI workflow](.github/workflows/ci.yml)

```sh
make build
make vet
make test
```

After changing prompts, the agent loop, or other behavior covered by the evaluations, run `make eval` manually. The 25-task suite includes real model calls and can incur charges. [Evaluation criteria and results (Chinese)](docs/cli-reference.md#运行评测)

[Product notes (Chinese)](PRODUCT.md) · [Repository guidelines (Chinese)](AGENTS.md) · [MIT license](LICENSE)
