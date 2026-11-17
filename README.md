# minicode

个人 CLI code agent(单用户,GLM 中转)。Go 实现;前身 mini-agent(Python 原型已退役,设计笔记保留在 notes/)。

## 安装与运行

```bash
go install ./cmd/minicode     # 二进制装到 ~/go/bin(确保在 PATH)
minicode                      # REPL:任意目录启动,工具圈死该目录
minicode eval                 # 10 任务评测集(改完任何东西跑这个)
minicode sessions             # 本项目历史会话列表
minicode stats                # 使用量聚合(总览/按天/Top5)
minicode --resume <id>        # 续聊历史会话
```

开发期快捷方式:`make build` / `make install` / `make test` / `make eval`。

- 工作目录 = 启动时所在目录,工具读写圈死其中(`MINI_AGENT_DIR` 可覆盖)
- 模型:GLM 中转(anthropic 协议),`secret.env` 兜底终端缺 `ANTHROPIC_*` 的场景
- `MINI_AGENT_MODEL` / `MINI_AGENT_PROFILE`(default/careful/bold)可切;权限四档 `--mode default|work|plan|yolo`,REPL 内 Shift+Tab 随手切
- 项目配置 `.minicode.toml`(provider 路由 + [permissions] 规则;旧名 `.mini-agent.toml` 沿用兼容)
- 会话存储 `~/.minicode/sessions/`(旧 `~/.mini-agent/` 首次运行自动迁移);单测:`make test`(圈死路径、截断、compaction、确认门、审计)

## 代码导读(概念 ↔ 文件)

| 概念 | 在哪 |
|---|---|
| 配置、密钥兜底、prompt + 三 profile | `internal/config` |
| agent loop(20 轮上限、工具错误非致命、panic 兜底) | `internal/agent` |
| provider 抽象:IR + `LanguageModel` 窄接口 + anthropic/openaicompat 双适配 + 流式 | `internal/llm` |
| 工具六件套 + 路径圈死 + 权限四档 + 确认门 | `internal/tools` + `internal/permission` |
| 上下文管理:单输出截断 + 对话边界摘要压缩 | `internal/history` |
| 会话 JSONL 事件流、resume、统计 | `internal/sessions` |
| task 子代理(隔离/报告回传) | `internal/task` |
| 评测集:10 任务 + 三条判分哲学 | `internal/eval` |

## 路线与笔记

- 设计笔记(学习产物):`notes/stage-0` ~ `stage-4`
- 首个周期(spec #14,票 #15–#28)已收官于 GitHub Issues;fog 项留在 wayfinder 图 #1,按使用数据逐个毕业
