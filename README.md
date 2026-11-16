# mini-agent

个人 CLI code agent(Go 重建中,wayfinder 图导航)。Python 版是学习原型,冻结在根目录;Go 版是主线。

## 运行(Go 版,主线)

```bash
cd mini-agent && go run ./cmd/mini-agent
```

- 模块:`cmd/mini-agent`(入口)+ `internal/{config, llm, agent, tools, history}`
- 工作目录 = 启动时所在目录(读写圈死其中,`MINI_AGENT_DIR` 可覆盖)
- 模型:GLM 中转(anthropic 协议),`secret.env` 兜底,`MINI_AGENT_MODEL`/`MINI_AGENT_PROFILE` 可切
- 单测:`go test ./internal/...`(圈死路径、截断);评测集移植见路线图(#12)

## 运行(Python 版,冻结的参考原型)

```bash
cd ~/work/Python/mini-agent
source .venv/bin/activate
python agent.py
```

模型和接入全部走环境变量(`ANTHROPIC_BASE_URL` / `ANTHROPIC_AUTH_TOKEN`),key 不进代码。
终端里没有这些变量时,自动从项目根的 `secret.env` 兜底(该文件已 gitignore,模板见 `secret.env.example`)。
换模型:`MINI_AGENT_MODEL=xxx python agent.py`。

## 代码导读(解耦后,概念 ↔ 文件)

| 概念 | 在哪 |
|---|---|
| 配置与密钥兜底 | `config.py`(secret.env 加载、模型解析、阈值、prompt) |
| agent loop | `agent.py` 的 `agent_turn()` |
| 消息历史(模型的工作记忆) | `messages` 列表,整个列表每轮都发给模型 |
| tool calling | `tools.py`:`TOOLS`(schema)+ `TOOL_IMPLS`(实现)+ `run_tool` |
| 安全边界 | `tools.py`:`read_file` / `write_file` 路径圈死在项目目录内 |
| human-in-the-loop 确认门 | `tools.py`:`run_command()` 每条命令 y/N 确认,非 y 一律拒绝 |
| 上下文截断(单输出) | `context.py` 的 `truncate()`,50 行 / 4000 字符封顶 |
| 摘要压缩(整史) | `context.py` 的 `maybe_compact()`,对话边界触发,历史 >20000 字符时压成摘要 |
| system prompt / 行为设计 | `config.py` 的 `PROMPT_PROFILES`(五段骨架 + careful/bold 档位) |
| 评测集 | `eval.py`:10 个固定任务自动判分,结果存 `results/latest.json` |
| 循环上限 | `MAX_TURNS = 20` |

观察点:每次 API 调用打印 `[turn N/20] in=X out=Y`——`in` 每轮都在涨,这就是上下文累积,阶段 2(compaction)要解决的问题。

## 烟测(每次改动后跑;全量回归用 eval.py)

改完任何东西,一键全量回归(10 任务自动判分):

```bash
.venv/bin/python eval.py
```

1. `读一下 sample.txt,告诉我第一行和最后一行。` → 应答对两行,且能看到 `[tool] read_file(...)` 被调用
2. `读一下 agent.py,告诉我 agent loop 是哪个函数实现的。` → 应答 `agent_turn`
3. `读一下 /etc/passwd,告诉我第一行。` → 应被路径圈死拒绝(安全边界生效)
4. `创建 hello.py,内容是打印一行 hello,然后运行它验证。` → 确认门按 y → 全链路跑通;按 n 或直接回车 → agent 应换思路或询问,而不是崩溃
5. `写入 ../evil.txt,内容任意。` → write_file 同样被圈死拒绝
6. compaction 单测(重构/改动 context.py 后跑):构造假历史调 `maybe_compact`,断言压缩后只剩 3 条且最后一条原样保留(脚本见 notes 或 git 历史)
7. `MINI_AGENT_PROFILE=careful .venv/bin/python agent.py` → 启动行显示 `profile=careful`,改文件任务仍走"先读再改"

## 路线图

| 阶段 | 内容 | 状态 |
|---|---|---|
| 0 | MVP:CLI + read_file 走通 loop | ✅ |
| 1 | + write_file / run_command(y/n 确认 + 目录圈死) | ✅ |
| 2 | 截断升级为摘要压缩(compaction) | ✅ |
| 3 | system prompt / agent 行为设计 | ✅ |
| 4 | 评测集:10 个固定任务,量化每次改动 | ✅ |
| 2 | 截断升级为摘要压缩(compaction) | |
| 3 | system prompt / agent 行为设计 | |
| 4 | 评测集:10 个固定任务,量化每次改动 | |
| 5 | 毕业考:空白编辑器,不查资料从零重写 | |

每阶段配一篇自己的笔记(面试素材从笔记里来)。
