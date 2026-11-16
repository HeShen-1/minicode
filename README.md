# mini-agent

个人 CLI code agent(单用户,GLM 中转)。Go 实现;Python 原型已退役(见 git 历史前两个 commit),设计笔记保留在 notes/。

## 运行

```bash
cd mini-agent && go run ./cmd/mini-agent      # REPL
go run ./cmd/mini-agent eval                  # 10 任务评测集(改完任何东西跑这个)
```

- 工作目录 = 启动时所在目录,工具读写圈死其中(`MINI_AGENT_DIR` 可覆盖)
- 模型:GLM 中转(anthropic 协议),`secret.env` 兜底终端缺 `ANTHROPIC_*` 的场景
- `MINI_AGENT_MODEL` / `MINI_AGENT_PROFILE`(default/careful/bold)可切
- 单测:`go test ./internal/...`(圈死路径、截断、compaction、确认门)

## 代码导读(概念 ↔ 文件)

| 概念 | 在哪 |
|---|---|
| 配置、密钥兜底、五段 prompt + 三 profile | `internal/config` |
| agent loop(20 轮上限、工具错误非致命、panic 兜底) | `internal/agent` 的 `Run` |
| provider 抽象:IR + `LanguageModel` 窄接口 + anthropic 适配 | `internal/llm` |
| 工具三件套 + 路径圈死 + y/N 确认门 | `internal/tools` |
| 上下文管理:单输出截断 + 对话边界摘要压缩 | `internal/history` |
| 评测集:10 任务 + 三条判分哲学 | `internal/eval` |

## 路线与笔记

- 路线由 wayfinder 图导航:`gh issue view 1 -R HeShen-1/mini-agent`(frontier、决议、fog 都在图上)
- 设计笔记(学习产物):`notes/stage-0` ~ `stage-4`
