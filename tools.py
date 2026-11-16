"""工具:agent 的"手"。

TOOLS 是工具的"说明书"(模型据此决定何时调用、传什么参数);
TOOL_IMPLS 是工具的"实现"(真正由我们执行)。两者按名字对应,
由 run_tool 接起来:错误不是异常,是回传给模型的输入。
"""

import subprocess

from config import BASE_DIR
from context import truncate

TOOLS = [{
    "name": "read_file",
    "description": "读取项目目录内的一个文本文件,返回其内容(过长会截断)。",
    "input_schema": {
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "相对项目目录的路径,如 'sample.txt'"}
        },
        "required": ["path"],
    },
}, {
    "name": "write_file",
    "description": "在项目目录内写入(覆盖)一个文本文件。",
    "input_schema": {
        "type": "object",
        "properties": {
            "path": {"type": "string", "description": "相对项目目录的路径"},
            "content": {"type": "string", "description": "要写入的完整文件内容"},
        },
        "required": ["path", "content"],
    },
}, {
    "name": "run_command",
    "description": "在项目目录内执行一条 shell 命令。每条命令都需要用户按 y 确认。",
    "input_schema": {
        "type": "object",
        "properties": {
            "command": {"type": "string", "description": "要执行的命令"}
        },
        "required": ["command"],
    },
}]


def read_file(path: str) -> str:
    target = (BASE_DIR / path).resolve()
    if not target.is_relative_to(BASE_DIR):  # 路径圈死:../ 或绝对路径在这里被拒绝
        return f"错误: 路径越界,只允许读取 {BASE_DIR} 内的文件。"
    if not target.is_file():
        return f"错误: 文件不存在: {path}"
    return truncate(target.read_text(encoding="utf-8", errors="replace"))


def write_file(path: str, content: str) -> str:
    target = (BASE_DIR / path).resolve()
    if not target.is_relative_to(BASE_DIR):  # 和 read_file 同一道门
        return f"错误: 路径越界,只允许写入 {BASE_DIR} 内的文件。"
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(content, encoding="utf-8")
    return f"已写入 {path}({len(content)} 字符)。注意: 直接覆盖原文件。"


def run_command(command: str) -> str:
    """执行 shell 命令,human-in-the-loop 确认门。

    shell 的能力没法像文件路径那样圈死(cd /、curl 都出得去),所以门是
    人工确认:每条命令人按 y 才执行。安全默认:EOF/回车/任何非 y = 拒绝。
    """
    print(f"  [确认] 要执行: {command}")
    try:
        answer = input("         允许吗? [y/N] ").strip().lower()
    except EOFError:  # 管道/非交互场景:输入已结束,安全默认 = 拒绝
        answer = ""
    if answer != "y":
        return "用户拒绝执行该命令。"
    try:
        proc = subprocess.run(
            command, shell=True, cwd=BASE_DIR, capture_output=True,
            text=True, timeout=60,
        )
    except subprocess.TimeoutExpired:
        return "错误: 命令超过 60 秒未完成,已终止。"
    out = proc.stdout or ""
    if proc.stderr:
        out += f"\n[stderr]\n{proc.stderr}"
    return truncate(f"[exit {proc.returncode}]\n{out}")


TOOL_IMPLS = {
    "read_file": read_file,
    "write_file": write_file,
    "run_command": run_command,
}


def run_tool(name: str, tool_input: dict) -> tuple[str, bool]:
    """执行一次工具调用,返回 (结果文本, 是否出错)。

    工具崩溃不终结 agent:错误作为 tool_result 回传给模型,
    让它自己决定下一步(比如换个路径重试)——这是 agent 区别于
    普通程序的关键:报错是它的输入,不是它的死刑。
    """
    impl = TOOL_IMPLS.get(name)
    if impl is None:
        return f"错误: 未知工具 {name}", True
    try:
        return impl(**tool_input), False
    except Exception as e:
        return f"错误: {e}", True
