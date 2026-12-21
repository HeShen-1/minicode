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

minicode is a terminal coding agent written in Go. Use it to read code, fix bugs, and run tests in your own repository. Follow a single task through the tool loop to understand how the agent works, then fork it to build your own coding assistant.

[Quick start](#quick-start) · [Core capabilities](#core-capabilities) · [Source code guide](#source-code-guide) · [Customize and fork](#customize-and-fork) · [CLI reference (Chinese)](docs/cli-reference.md)

## Quick start

You need Go 1.27.0 or later. Clone the repository and install the command. Make sure Go's binary directory (usually `~/go/bin`) is on your `PATH`.

```sh
git clone https://github.com/HeShen-1/minicode.git
cd minicode
go install ./cmd/minicode
minicode --version # or minicode version --short / --json
```

Run `minicode setup` to launch the interactive configuration wizard. It writes your default provider, model, API key environment variable name, and UI language (`en` / `zh`) to `~/.config/minicode/config.toml`—API key values always come from your shell environment, never plaintext TOML. On first launch in an interactive terminal, if both the global config and recognized key environment variables are missing, minicode offers a skippable setup wizard automatically. [Model configuration (Chinese)](docs/cli-reference.md#配置模型)

Inside a project directory, run `minicode trust` to allow its `.minicode.toml` to provide full overrides. Start an interactive session with `minicode`, or pass `--lang zh` (or set `language = "zh"` in `config.toml`) for the Chinese UI. Type `/` for the command menu, `/help` for the command list, and `/exit` (or `Ctrl+D` on empty input / `Ctrl+C` when idle) for a clean exit.

```sh
minicode setup
cd /path/to/your/project
minicode trust
minicode
minicode --lang zh
```

For scripts and automation, use `-p` for a single prompt or `--print -` to read a multi-line prompt from stdin. The final answer goes to stdout and diagnostics go to stderr. Afterward, inspect the recorded audit trail for the latest session in the current project.

```sh
minicode -p "Summarize the test entry points in this repository"
cat task.txt | minicode --print -
minicode inspect --latest
```

## Core capabilities

- **Primary-screen streaming TUI with Starship ribbon**. Built on Bubble Tea v2, minicode docks the composer to the bottom of the primary screen while committed answers, tool summaries, and inline diffs flow into native terminal scrollback for native scrolling and text selection. The startup header renders a Starship-style semantic ribbon that auto-detects Git branch/dirty/ahead-behind status and Go / Node / Python / Rust runtime versions within a bounded probe budget.
- **Interactive pickers above the composer and horizontal `/effort` slider**. Type `@` to fuzzy-pick workspace files (supporting `@file:L1-L2` line ranges) or `/` for the aligned slash-command menu. `/model`, `/provider`, `/mode`, `/resume`, and `/thinking` open interactive selectors above the input box, while `/effort` opens a horizontal slider (`←`/`→` from `off` to `max`).
- **Clear `/model` vs. `/provider` separation**. `/model` prioritizes models configured under the active provider (with a quick jump to switch providers at the bottom). Switching to another provider goes through `/provider` and verifies that its API key environment variable is ready.
- **Live thinking stream and clean exit**. Thinking blocks stream live and collapse to a compact audit line when done; press `Ctrl+O` anytime to expand the last thinking body (or `/thinking on` to auto-expand). Exiting clears the bottom composer area cleanly and, if conversation turns occurred, leaves only a compact `minicode --resume <id>` hint.
- **Explicit image attachments**. Press `Ctrl+V` / `Alt+V` or run `/paste` to load clipboard images asynchronously, or `/attach <path>` for workspace images. Loading enforces timeout, byte, and decoded-pixel guardrails; remove staged images with `/attach rm <n>`, `Backspace` on empty input, or `/attach clear`. Configure limits under `[attachments]`.
- **Four-state permissions and project trust boundary**. Prompts offer `Deny`, `Once`, `Session`, and `Always` depending on action type and safety rules (compound commands, redirects, and dangerous commands are never remembered). Untrusted projects can only tighten permissions and cannot silently change endpoints, widen permissions, or start MCP servers.
- **Auditable sessions and default-off `web_fetch`**. `minicode inspect` reports recorded model requests, context compaction, tool approvals, and token usage from the same structured JSONL event stream stored in `~/.minicode/sessions/` (isolated by canonical workspace path hash). `web_fetch` is off by default, requires explicit opt-in and independent network permission, enforces OWASP SSRF protections across URL/DNS/connection/redirects, and isolates fetched content as untrusted data.

## Give it a task

Adapt this **example prompt** to your project by replacing `./bin/mycli status | cat` and the expected output.

```text
Running ./bin/mycli status | cat prints an extra blank line to stdout.
I expect a single line containing ready, followed by one newline.

Reproduce the problem, find where the extra line comes from, and make the smallest fix.
Show me the diff. Then rerun the original command and the relevant tests, and report the output of each.
```

## How the tool loop works

Suppose the model first requests `run_command` for the example above. minicode checks the request against its permission rules, then records the command output or the reason for denial in the conversation history, paired with the tool call ID. The model receives that history on its next call and uses it to choose a file to read, request an edit, or finish its answer.

```text
Start the history with the user's request
Repeat until the model finishes its answer
    Send the system instructions, available tools, and history to the model
    Append the reply, including any tool requests, to the history
    If the model requested no tools, return its answer
    Process each tool request in order
    Append all results in one message, each paired with its call ID
```

A user interrupt or a model error also ends the turn. The main agent has no default turn limit; set `[agent] max_turns = <n>` to add a cap. Duplicate tool-call loop detection and mid-turn compaction are controlled by `[agent] loop_detection` and `[agent] turn_compaction`.

## Source code guide

1. `cmd/minicode/` parses flags and configuration, wiring both interactive TTY sessions and `--print` to the same execution engine. [CLI entry](cmd/minicode/main.go) · [Interactive host](cmd/minicode/ui_host.go)
2. `internal/runner/` assembles the model, permissions, tools, and session recorder, running turns and emitting structured events. [Turn engine](internal/runner/engine.go)
3. `internal/agent` drives the model/tool loop via `Agent.Run`, dispatching tool calls through `internal/tools/`. [Agent loop](internal/agent/agent.go) · [Tool registry](internal/tools/tools.go)
4. `internal/sessions/` persists replayable sessions and audit events for `--resume` and `inspect`. [Recorder](internal/sessions/recorder.go)
5. `internal/ui/` consumes Runner events to render streaming output, the Starship ribbon, tool results, and approval prompts on the primary screen. [Primary-screen UI](internal/ui/run.go)

## Customize and fork

| What you want to change | Where to start |
| --- | --- |
| Add project instructions or a `/command` | Put instructions or a Markdown command template in the working directory. [Project instructions and custom commands (Chinese)](docs/cli-reference.md#项目指令与自定义命令) |
| Connect an existing external tool | Configure a stdio MCP server in global or trusted project config. [MCP tools (Chinese)](docs/cli-reference.md#mcp-工具) |
| Add a native Go tool to your fork | Follow an existing tool's parameter schema and execution, then register it in the Runner toolset. [Read-file tool](internal/tools/read.go) · [Tool wiring](internal/runner/tools.go) |
| Return images from a tool | Implement `RunRich` returning text blocks plus `BlockImage` on the same `tool_result`. [Attachment pipeline](internal/attach/attach.go) |
| Change when the agent continues or stops | Inspect the post-response branching in the main loop and trace what enters the next turn. [Agent loop](internal/agent/agent.go) |
| Change which actions need approval | File and shell command decisions live in the permission package. [Permission decisions](internal/permission/permission.go) · [Command rules](internal/permission/execute.go) |

For keyboard shortcuts, session recovery, and configuration examples, see the [CLI reference (Chinese)](docs/cli-reference.md). For protocol details, streaming quirks, cache accounting, and error/retry behavior across the 5 built-in presets, see the [Provider Compatibility Matrix](docs/provider-compatibility.md).

## Development and checks

Run `make check` locally to cover formatting, build, vet, full tests, and race detection across `internal/`. When touching the interactive host or UI, also run race tests on `cmd/minicode` and verify in a real terminal or PTY. [CI workflow](.github/workflows/ci.yml)

```sh
make check
go test -race ./cmd/minicode/...
```

After changing prompts, the agent loop, or other behavior covered by the evaluations, run `make eval` manually. The 25-task suite includes real model calls and can incur charges. [Evaluation criteria and results (Chinese)](docs/cli-reference.md#运行评测)

[Product notes (Chinese)](PRODUCT.md) · [Repository guidelines (Chinese)](AGENTS.md) · [MIT license](LICENSE)
