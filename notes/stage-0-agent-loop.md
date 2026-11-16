# 阶段 0 笔记:手写最小 agent loop

> 用法:每节先自己答(能默写就默写),卡住了再翻 agent.py 对应行号。
> 填完最后一节的"合卷重画",这篇笔记才算完成。

## 1. 一句话定义

用一句话向面试官解释:agent 和"一次 LLM 调用"的区别是什么?

**答**:一次 LLM 调用只有"一问一答";agent 把模型生成包进一个**循环**——模型可以调用工具、看到执行结果、再决定下一步,直到任务完成。原来由人肉充当的"连接器"(运行结果、递回报错、安排下一步)被代码取代。这正是"模型能力提升 vs 工程系统组织"两条路线里的后者。

## 2. agent loop(核心,面试白板题)

不看代码,默写伪代码。提示:4 步。

**答**:

```
messages = [用户输入]
循环(最多 MAX_TURNS 次):
    response = 调模型(整个 messages + 工具说明书 TOOLS)
    messages 追加 response(assistant 角色)
    若 response 里没有 tool_use 块:返回其中的文本   # ← 终止条件
    逐个执行 tool_use 块(name + input),出错也产出 is_error 结果
    把所有 tool_result 挂到 tool_use_id 上,作为**一条** user 消息追加进 messages
```

对照:agent.py `agent_turn()`。最容易漏的两处:终止条件(没有 tool_use 就停)和回传(tool_result 必须挂 id、必须合并进单条 user 消息)。

## 3. 消息历史 = 模型的工作记忆

- **为什么每轮把整个 messages 列表重发?** 模型是无状态的——API 每次调用互相独立,它"记得"对话的唯一原因是把完整历史重发。messages 列表就是它全部的工作记忆,离开这个列表它什么都不记得。
- **`in=233 → 377` 的差值里是什么?** 刚 append 进去的上一轮内容:assistant 的回复(含 tool_use)+ 工具输出(tool_result)。
- **解释了哪个根本代价?** 上下文窗口有限 + 每轮全量重发,token 成本随轮数累积增长 → 所以必须做截断/摘要压缩(compaction,阶段 2 主题)。

## 4. tool calling 全链路

1. **TOOLS schema**——给模型看的说明书,决定它何时调用、传什么参数
2. **tool_use block**——模型返回的结构化调用请求(name / input / id)
3. **执行结果**——我们跑 TOOL_IMPLS 里的实现,拿到文本(错误也是文本,is_error 标记)
4. **tool_result**——回传时 `tool_use_id` 必须与 tool_use 的 `id` 一一对应;**多条结果合并进同一条 user 消息**(API 要求,也保住并行工具调用)

## 5. 四个工程边界(每个一句话:解决什么问题)

| 边界 | 解决什么问题 | 在哪 |
|---|---|---|
| 截断 truncate() | 单个工具输出过大灌爆历史,越聊越笨且烧钱(50 行/4000 字符砍尾) | `truncate()` |
| 路径圈死 is_relative_to | 防工具越界读写项目外文件(../、绝对路径、符号链接都在 resolve 后被拦) | `read_file()` / `write_file()` |
| MAX_TURNS | 模型可能无限循环调工具,硬上限防失控烧 token | `agent_turn()` for 循环 |
| is_error 回传 | 工具报错是模型的**输入**而不是进程的死刑,让它自行换路重试 | `run_tool()` |

## 6. 亲手踩过的坑(面试讲这个最加分)

- 环境变量只在 Claude Code 进程里有,我的终端没有 → 学到:**env 有作用域**;secret 落地的标准姿势 = 项目本地 secret.env + .gitignore + `os.environ.setdefault` 兜底(真实环境变量优先)。
- Ctrl+C 甩栈 → 学到:human-in-the-loop 最底层形态 = **人类任何时刻可以中断/否决**,且中断不能污染历史(对话可继续);阶段 1 的 y/n 确认门是同一原则的进阶版——动作发生前否决。

## 7. 合卷重画(本笔记的验收)

合上代码和这篇笔记,白纸画出完整 loop(含 tool_result 回传和终止条件)。
画得出来 → 阶段 0 毕业;画不出来 → 回到第 2 节。

(完成日期:____ ← 这一格只能你自己填:画完一次白纸 loop 再回来填)
