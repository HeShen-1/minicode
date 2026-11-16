"""上下文管理:模型的"工作记忆"既要有上限,也要能保鲜。

两层防线,作用对象不同:
  truncate()      — 单个工具的输出(防一次读大文件灌爆),阶段 0 就有
  maybe_compact() — 整个对话历史(防多轮累积),阶段 2 新增
"""

from config import COMPACT_PROMPT, COMPACT_THRESHOLD_CHARS, MAX_TOOL_CHARS, MAX_TOOL_LINES, MODEL


def truncate(text: str) -> str:
    """上下文截断:工具输出封顶,砍尾并标注。

    没有这层,一次读大文件就能把消息历史撑爆——模型可用的"注意力"被
    塞满无关内容,表现就是越聊越笨(而且每轮请求都在为这些 token 付费)。
    """
    lines = text.splitlines()
    if len(lines) <= MAX_TOOL_LINES and len(text) <= MAX_TOOL_CHARS:
        return text
    kept = "\n".join(lines[:MAX_TOOL_LINES])[:MAX_TOOL_CHARS]
    return f"{kept}\n\n[... 已截断:原本共 {len(lines)} 行 ...]"


def _render(message: dict) -> str:
    """把一条消息渲染成给摘要模型看的纯文本。

    历史里住着三种东西:字符串 content、SDK block 对象(text/tool_use,
    来自模型的回复)、我们构造的 dict(tool_result)。直接 str() 整个
    列表会得到一堆 repr 壳,既浪费 token 又难读,所以逐块摘出来。
    """
    content = message["content"]
    if isinstance(content, str):
        return content
    parts = []
    for block in content:
        if isinstance(block, dict) and block.get("type") == "tool_result":
            parts.append(f"[工具结果] {block['content']}")
        elif getattr(block, "type", None) == "text":
            parts.append(block.text)
        elif getattr(block, "type", None) == "tool_use":
            parts.append(f"[调用 {block.name} {block.input}]")
    return "\n".join(parts)


def _summarize(client, history: list) -> str:
    """调一次模型,把旧历史压成摘要。"""
    transcript = "\n".join(
        f"{'用户' if m['role'] == 'user' else '助手'}: {_render(m)}" for m in history
    )
    response = client.messages.create(
        model=MODEL,
        max_tokens=1024,
        messages=[{"role": "user", "content": f"{COMPACT_PROMPT}\n\n{transcript}"}],
    )
    return "\n".join(b.text for b in response.content if b.type == "text")


def maybe_compact(client, messages: list) -> None:
    """对话边界的摘要压缩(compaction)。就地修改 messages。

    为什么在对话边界(用户刚说完话、agent 动手前)压缩,而不是 loop 中间?
    loop 中间切断历史,可能正好把 tool_use 和它的 tool_result 拆散,
    下一次请求直接被 API 拒;对话边界永远落在安全切点上。
    压缩后只剩三条:摘要(user)+ 确认(assistant)+ 刚说的原话(user)。
    压缩失败(网络等)→ 放弃本轮压缩:宁可变贵,不可变崩。
    """
    if sum(len(str(m)) for m in messages) < COMPACT_THRESHOLD_CHARS:
        return
    latest = messages[-1]  # 用户刚说的话必须原样保留,不进摘要
    try:
        summary = _summarize(client, messages[:-1])
    except Exception:
        print("  [compact] 摘要调用失败,本轮保留原历史")
        return
    messages[:] = [
        {"role": "user", "content": f"[之前对话的摘要]\n{summary}"},
        {"role": "assistant", "content": "收到,我在这个基础上继续。"},
        latest,
    ]
    print(f"  [compact] 历史已压缩为摘要({len(summary)} 字符)")
