"""mini-agent — 手写最小 coding agent(学习项目)

解耦后各概念的家:
  config.py   -> 参数、模型解析、secret.env 兜底、各 prompt
  tools.py    -> 工具三件套:read_file / write_file / run_command(schema + 实现 + run_tool)
  context.py  -> 上下文管理:truncate 单输出截断 / maybe_compact 整史压缩
  agent.py    -> agent loop(心脏)+ CLI

agent loop 一轮的走向:
  1. 把"全部历史"发给模型(messages 整个列表,不是只发新消息)
  2. 模型要么直接回答(text block),要么要求调工具(tool_use block)
  3. 我们执行工具,结果作为 tool_result 追加进历史,回到 1
  4. 直到模型某轮不再调工具(认为答完了),或撞到 MAX_TURNS
"""

from dataclasses import dataclass

import anthropic

from config import MAX_TURNS, MODEL, PROFILE, SYSTEM_PROMPT
from context import maybe_compact
from tools import TOOLS, run_tool


@dataclass
class RunResult:
    """一次用户输入的完整执行结果。

    CLI 只用 answer;评测(eval.py)还需要轮数和 token 消耗——
    返回结构化结果而不是裸字符串,调用方各取所需。
    """
    answer: str
    turns: int
    tokens_in: int   # 各轮 input_tokens 之和 = 这次任务的真实总消耗
    tokens_out: int


def run_agent(client: anthropic.Anthropic, messages: list) -> RunResult:
    tokens_in = tokens_out = turns = 0
    for turn in range(1, MAX_TURNS + 1):
        turns = turn
        try:
            response = client.messages.create(
                model=MODEL,
                max_tokens=4096,
                system=SYSTEM_PROMPT,
                tools=TOOLS,
                messages=messages,
            )
        except anthropic.APIConnectionError:
            return RunResult("(网络错误:SDK 内置重试已用尽,连接仍失败)", turns, tokens_in, tokens_out)
        except anthropic.APIStatusError as e:
            return RunResult(f"(API 错误 {e.status_code}: {e.message})", turns, tokens_in, tokens_out)

        tokens_in += response.usage.input_tokens
        tokens_out += response.usage.output_tokens
        # usage 让"历史在膨胀"看得见:每轮的 in 都比上一轮大
        print(f"  [turn {turn}/{MAX_TURNS}] in={response.usage.input_tokens} out={response.usage.output_tokens}")

        messages.append({"role": "assistant", "content": response.content})

        tool_uses = [b for b in response.content if b.type == "tool_use"]
        if not tool_uses:  # 没有工具调用 → 模型认为本轮任务完成
            answer = "\n".join(b.text for b in response.content if b.type == "text") or "(模型没有返回文本)"
            return RunResult(answer, turns, tokens_in, tokens_out)

        results = []
        for block in tool_uses:
            output, is_error = run_tool(block.name, dict(block.input))
            print(f"  [tool] {block.name}({dict(block.input)}) → {output[:60]!r}")
            results.append({
                "type": "tool_result",
                "tool_use_id": block.id,  # 必须与 tool_use block 的 id 对应
                "content": output,
                "is_error": is_error,
            })
        # 所有 tool_result 放进同一条 user 消息(API 要求,也保住并行调用的可能)
        messages.append({"role": "user", "content": results})

    return RunResult(f"(撞到 {MAX_TURNS} 轮循环上限,强制停止)", turns, tokens_in, tokens_out)


def agent_turn(client: anthropic.Anthropic, messages: list) -> str:
    """CLI 兼容壳:只要答案文本。"""
    return run_agent(client, messages).answer


# ---------- CLI 入口 ----------

def main() -> None:
    client = anthropic.Anthropic()  # 自动读环境里的 ANTHROPIC_AUTH_TOKEN / ANTHROPIC_BASE_URL
    print(f"mini-agent 已启动 (model={MODEL}, profile={PROFILE})。输入问题,Ctrl-D 或 exit 退出。")
    messages: list = []  # 跨轮次保留的对话历史——模型唯一的记忆
    while True:
        try:
            user = input("\n你> ").strip()
        except EOFError:
            print("\n再见!")
            return
        except KeyboardInterrupt:
            print("\n(已中断退出)")
            return
        if not user:
            continue
        if user.lower() in {"exit", "quit"}:
            return
        messages.append({"role": "user", "content": user})
        maybe_compact(client, messages)  # 对话边界压缩:动手前先瘦身(阶段 2)
        try:
            print(f"agent> {agent_turn(client, messages)}")
        except KeyboardInterrupt:
            # 人在 agent 干活时按 Ctrl+C:夺回控制权,但历史保留,对话不废
            print("\n(本轮已中断,可继续提问)")


if __name__ == "__main__":
    main()
