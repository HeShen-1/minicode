"""mini-agent 配置:所有可调参数集中在这一个文件。

解耦原则:改参数只进这个文件,别处的代码不该出现魔法数字。
"""

import os
from datetime import date
from pathlib import Path

BASE_DIR = Path(__file__).resolve().parent  # 安全边界:只许读写这个目录内的文件

MAX_TURNS = 20                    # agent loop 硬上限,防失控烧 token
MAX_TOOL_LINES = 50               # 单个工具输出截断:最多这么多行
MAX_TOOL_CHARS = 4000             # ...以及最多这么多字符
COMPACT_THRESHOLD_CHARS = 20000   # 整个历史超过这么多字符 → 触发摘要压缩(阶段 2)
                                  # 阈值不能太大:压缩调用自己要把全部历史塞进一次请求


def _load_local_env() -> None:
    """密钥兜底:终端里没有 ANTHROPIC_* 时,从项目根的 secret.env 补上。

    secret.env 是本机私有文件(已在 .gitignore 里),key 永不进代码、不进 git。
    用 setdefault:真实环境变量优先,所以 Claude Code 等环境里不受影响。
    """
    env_file = BASE_DIR / "secret.env"
    if not env_file.is_file():
        return
    for line in env_file.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, _, value = line.partition("=")
        os.environ.setdefault(key.strip(), value.strip().strip('"').strip("'"))


_load_local_env()


def _default_model() -> str:
    """从环境取模型名;"[1M]" 这类后缀是客户端标记,API 不认,剥掉。"""
    m = os.environ.get("ANTHROPIC_MODEL", "glm-5.3-flash")
    return m.split("[", 1)[0]


MODEL = os.environ.get("MINI_AGENT_MODEL") or _default_model()

# ---------- system prompt:agent 行为的控制面 ----------
# 工业级 system prompt 的五段骨架:身份 / 环境事实 / 工具策略 / 输出风格 / 约束。
# 想改变 agent 行为,第一杠杆是这里,不是改代码——阶段 3 的全部内容。

_IDENTITY = "你是 mini-agent,运行在用户终端里的编程助手。"

# 环境事实:模型自己不可能知道、且工具也查不到的静态/慢变上下文。
# 动态生成(日期);注意:动态内容会破坏 prompt 缓存——真实系统要权衡。
_ENVIRONMENT = (
    f"工作目录: {BASE_DIR}(读写只限此目录)\n"
    f"操作系统: Linux;Python 命令是 python3(本机没有 python)\n"
    f"今天: {date.today().isoformat()}"
)

_TOOL_POLICY = """工具使用策略:
- 先读再改:修改任何文件前,先 read_file 确认现状
- 命令最小化:只跑必要命令,一次一条(run_command 每条都需用户按 y 确认,可能被拒)
- 被拒或报错:换思路或问用户,不要原样重试"""

_OUTPUT_STYLE = "回答用中文,先结论后细节,简洁。"

_CONSTRAINTS = "不碰项目目录外的任何东西;不确定就问,不猜。"

_BASE_PROMPT = f"{_IDENTITY}\n\n{_ENVIRONMENT}\n\n{_TOOL_POLICY}\n\n{_OUTPUT_STYLE}\n\n{_CONSTRAINTS}"

# 行为倾向档位:A/B 实验用。同一任务、不同 profile,行为差异就是 prompt 的效力证据。
PROMPT_PROFILES = {
    "default": _BASE_PROMPT,
    "careful": _BASE_PROMPT + "\n\n行为倾向:宁可多问,不可错改。任何写入前先读现状;把握不足时,先向用户陈述计划再动手。",
    "bold": _BASE_PROMPT + "\n\n行为倾向:自主推进。能自己决定就直接做,不要请示;只在真正两难时才问用户。",
}

PROFILE = os.environ.get("MINI_AGENT_PROFILE", "default")
SYSTEM_PROMPT = PROMPT_PROFILES[PROFILE]

COMPACT_PROMPT = (
    "把下面的 agent 对话历史压缩成一份摘要,供你自己在后续对话中继续任务时使用。"
    "必须保留:用户的目标、已执行的动作(读/写了哪些文件、跑了哪些命令及结果)、"
    "重要发现、尚未解决的问题。控制在 500 字以内,直接输出摘要正文。"
)
