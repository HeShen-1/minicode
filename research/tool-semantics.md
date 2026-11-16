# 工具语义参考:Claude Code 与 codex CLI 的工具契约

> 研究票 #5 产出 · 2026-11-16 · 供 mini-agent Go 重建直接对照。
> 参考对象与来源等级:
> - **Claude Code(CC)**:官方文档(2026-11-16 抓取)+ 本机运行实例随产品分发的 tool description(细粒度数字以它为准,文档未记载处已标注);
> - **OpenAI codex CLI**:源码 tag `rust-v0.169.0`(2026-11-13 release),所有错误字符串与 schema 均原样摘自源码,非训练记忆。
>
> 格式:每工具「输入 schema / 输出契约 / 失败语义 / 设计要点(为什么这么设计)」。

## 0. 速查表(总对照)

| 能力 | Claude Code | codex CLI | 关键差异 |
|---|---|---|---|
| 读文件 | 专用 `Read`:offset/limit 分页、cat -n 行号、行数+token 双上限、默认不读全文件 | 无专用工具,走 shell(`cat`/`rg`),工具层只做 token 截断 | CC 把「读」收进工具层做上限与权限判定;codex 靠 prompt 约定模型自己控制读取量 |
| 写/改文件 | `Write`(整文件覆盖)+ `Edit`(唯一 old_string 精确替换) | 统一 `apply_patch`(V4A diff,单裸字符串,Add/Update/Delete/Move 一体) | CC 逐点替换、强唯一性防呆;codex 统一 diff 格式,模型针对训练 |
| 文件名匹配 | `Glob`(mtime 排序,100 文件上限,默认无视 .gitignore) | 无,shell `rg --files`/`find` | |
| 内容搜索 | `Grep`(ripgrep 语义,三种 output_mode,默认尊重 .gitignore) | 无,shell `rg`(prompt 明确引导) | |
| 子任务 | `Task`/`Agent` 工具:独立 context window,父只见最终报告 | `spawn_agent` 系列(multi_agent V1 默认开但已 Deprecated / V2 默认关) | CC 的子代理语义更成熟稳定 |
| 权限模型 | 规则引擎(deny→ask→allow 固定序)+ 6 种 permission mode + settings 五级 | 沙箱 3 档 + 审批策略 + execpolicy 静态规则 | CC 按「工具×参数×规则」逐调用判定;codex 按「命令×路径×网络」在沙箱内静默放行、越界才问人 |

---

## 1. Read(CC)/ shell 读文件(codex)

### 1.1 Claude Code `Read`

**输入 schema**
- `file_path`(string,必填,绝对路径);读目录、读不存在的文件 → 报错(列目录用 shell `ls`)
- `offset`(number,起始行号)、`limit`(number,行数)——「已知要哪段就只读那段」
- `pages`(PDF:≤10 页可整读;更长必须按区间,每次最多 20 页)
- `allow_large`(bool,v2.1.296+):越过常规上限一次读完,额度按会话 context window 剩余空间算

**输出契约**
- `cat -n` 格式:行号从 1 起,行号后一个 tab;图片(PNG/JPEG/GIF/WebP)直接视觉返回;`.ipynb` 按 cell 返回;按扩展名拒绝二进制
- 上限(现行契约,行数制与 token 制并存,版本相关):
  - 文档(tools-reference.md「Large files」):单次调用上限 **25,000 tokens**(`CLAUDE_CODE_FILE_READ_MAX_OUTPUT_TOKENS` 可调);整文件 **>256 KB 直接拒绝**,要求 offset/limit 分页
  - 分发工具描述(本机运行版本,2026-11-16):默认最多读 **2000 行**;**单行 >2000 字符截断**
  - 超限的整文件读 → 返回第一页 + `PARTIAL view` 通知(告知已读比例与续读方法);带 offset/limit 仍超 → 报错并指引「用 offset/limit 分页或改用 Grep 搜索」
- 空文件返回通知;offset 越界返回实际行数通知

**失败语义**
- 目录/不存在/二进制 → 明确报错文本,不崩溃
- 超限不是纯失败而是「部分成功 + 指引」:错误文本被设计成下一步指令(分页或改用 Grep)

**设计要点**
- 默认不全读是上下文经济学:大文件一次吞掉会挤爆 context window。token/行数上限迫使模型分页,报错文本直接把模型推向「分片或搜索」——**用失败语义做引导(steering via error)**,官方无独立 rationale 段落,动机全部内嵌在限制与报错行为中
- 行号(cat -n)服务于下游:Edit 的 old_string 要对齐真实缩进、模型可按行区间 offset 重读
- 注意:`PARTIAL view` 的部分读**不算**满足 Edit 的 read-before-edit 前置(见 §2)

### 1.2 codex 对应物:shell 读文件
- 无专用 Read;文本读取一律 `exec_command`(`cmd` 是**单条命令字符串**,整段交用户默认 shell)+ prompt 约束:`"Do not use python scripts to attempt to output larger chunks of a file."`
- 输出截断在工具层兜底:`max_output_tokens` 默认 10000;超限返回文本 header(`Original token count: N` / `Wall time` / `exit code`)+ 截断输出
- 设计要点:读取量控制外包给模型行为(prompt + 训练),工具层只兜底截断;CC 则把控制收进工具契约——**重建时选哪边,取决于你信不信模型的自我节制**

---

## 2. Edit(CC)/ apply_patch(codex)

### 2.1 Claude Code `Edit`

**输入 schema**
- `file_path`(必填)
- `old_string`(必填):必须与文件**逐字节精确匹配**(含缩进;从 Read 输出复制时要剥掉行号前缀);**必须唯一命中**
- `new_string`(必填,必须 ≠ old_string)
- `replace_all`(bool,默认 false):替换所有出现

**输出契约 / 成功前置**
- **read-before-edit**:本会话内必须先 Read 过该文件,否则调用直接失败;`Write` 覆盖已存在文件同理(新建文件无需)
- old_string 唯一命中才执行;多处命中且 replace_all=false → 失败

**失败语义(防呆矩阵;报错文本版本相关,以行为契约为准)**
| 防呆点 | 行为 |
|---|---|
| 未读先改 | 拒绝:必须先 Read——强制模型基于真实文件内容而非记忆编辑 |
| old_string 多处命中 | 拒绝,报错含命中次数 → 模型要么加长 old_string 上下文,要么显式 `replace_all` |
| old_string 不存在 | 拒绝(「String to replace not found」语义,含重试计数)→ 模型重读文件自纠 |
| old_string == new_string | 拒绝:无变化的编辑是模型幻觉信号,契约明文「must be different from old_string」 |
| Read 后文件被外部修改 | 拒绝,要求重读(stale read 防护) |

**设计要点(错误信息怎么写才能让模型自纠)**
- str_replace 而非整写/行号 patch:省 token(只传差异)、防误伤未变区域、唯一性检查天然是乐观锁
- 唯一性规则把「改哪一处」的歧义强制摊回给模型:要么收窄上下文,要么显式 replace_all——**不允许静默改错地方**
- 每条错误都是「可执行的下一步」:命中次数、not found、先 Read——模型拿到错误即可自纠,这正是 notes/stage-1「拒绝是输入,不是死刑」的工业级实现
- 对比:CC 的匹配是**严格精确**,无模糊降级;模糊匹配是 codex 的选择(下)

### 2.2 codex 对应物:apply_patch(V4A)

**输入 schema(两条路径并存,rust-v0.169.0)**
1. 独立 freeform 工具(model catalog `apply_patch_tool_type == Freeform` 时注册):**输入是单个裸字符串**(整段 patch,不包 JSON)。description 原文:`"The apply_patch tool can be used to edit files. This is a FREEFORM tool, so do not wrap the patch in JSON."`
2. shell 拦截:`exec_command` 的 cmd 为 `apply_patch <<'EOF' … EOF` 形态时,执行前拦截走同一管线;裸 patch 作整条命令被拒:`"patch detected without explicit call to apply_patch. Rerun as [\"apply_patch\", \"<patch>\"]"`
3. 另有独立 `apply_patch` 可执行文件(argv[1] 或 stdin)

**补丁格式(lark grammar 原文,`core/assets/tools/apply_patch.lark`)**
```
start: begin_patch hunk+ end_patch
begin_patch: "*** Begin Patch" LF
end_patch: "*** End Patch" LF?
hunk: add_hunk | delete_hunk | update_hunk
add_hunk: "*** Add File: " filename LF add_line+
delete_hunk: "*** Delete File: " filename LF
update_hunk: "*** Update File: " filename LF change_move? change?
change_move: "*** Move to: " filename LF
change_context: ("@@" | "@@ " /(.+)/) LF
change_line: ("+" | "-" | " ") /(.*)/ LF
eof_line: "*** End of File" LF
```
- Add File 要求**全文**(`+` 行逐行拼接,文件恒以换行结尾),可覆盖已存在文件,父目录不存在自动创建
- Update File 第一个 chunk 可省略 `@@`;`*** End of File` 匹配先试文件末尾;同路径一次操作只能出现一次(`"multiple operations target {path}"`)
- lenient 解析(`PARSE_IN_STRICT_MODE = false`):patch 可被 heredoc 包裹自动剥离;行尾风格保留(新增行用文件首选行尾)

**输出契约**
- 成功:`"Success. Updated the following files:"` + 每文件一行 `A/M/D {path}`
- **先验证后写**(`verify_apply_patch_args`):语义错误在写盘前抛 → `"apply_patch verification failed: {err}"`;解析错误包装为 `"invalid hunk at line {line_number}, {message}"`
- 沙箱拒绝 → `"patch rejected: {reason}"`,reason 原文如 `"writing outside of the project; rejected by user approval settings"`、`"writing is blocked by read-only sandbox; rejected by user approval settings"`

**失败语义(错误串原样摘自源码)**
| 场景 | 错误串 |
|---|---|
| 缺哨兵 | `The first line of the patch must be '*** Begin Patch'` / `The last line of the patch must be '*** End Patch'` |
| hunk 头非法 | `'{line}' is not a valid hunk header. Valid hunk headers: '*** Add File: {path}', '*** Delete File: {path}', '*** Update File: {path}'` |
| 上下文缺 @@ | `Expected update hunk to start with a @@ context marker, got: '{line}'` |
| 行前缀非法 | `Unexpected line found in update hunk: '{line}'. Every line should start with ' ' (context line), '+' (added line), or '-' (removed line)` |
| 上下文匹配不中 | `Failed to find context '{ctx_line}' in {path}` / `Failed to find expected lines in {path}:\n{old_lines}` |
| 部分应用 | 中途 I/O 失败**不自动回滚**,已写文件保留,错误携带已提交清单(`AppliedPatchDelta`);exit code 1;空 patch → `"No files were modified."` |

- 上下文匹配有**四级模糊降级**(`seek_sequence.rs`):精确 → trim_end → trim 两端 → Unicode 标点归一化(EN DASH/花引号/不换行空格 → ASCII);`*** End of File` 先从文件末尾试
- 设计上的分工:**模糊匹配容忍模型的细微失真,「先整体验证后写」保证不写脏**——与 CC 的「严格匹配 + 唯一性」是同一目标的两条路线

**设计要点**
- 统一 diff 一次调用可改多文件、增删移一体,模型针对该格式训练(`apply_patch_spec.rs` 注释 "Well-suited for GPT-5 models");CC 的 str_replace 是逐点小改,依赖模型的上下文摘录能力
- codex prompt 明确禁止改后重读:`"Do not waste tokens by re-reading files after calling apply_patch on them. The tool call will fail if it didn't work."`——用「失败必然可见」的承诺换掉读回验证的成本
- 两家共同点:**错误信息全部为模型自纠而写**(枚举合法值、回显出错行、给出建议命令)

---

## 3. Glob / Grep(CC)/ shell rg(codex)

### 3.1 Claude Code `Glob`
**输入 schema**:`pattern`(标准 glob,`**` 递归)、`path`(可选,目录)
**输出契约**:按**修改时间排序**的路径列表,**上限 100 个文件**,触顶带 truncation flag 提示收窄 pattern
**失败语义**:权限判定先于路径存在性检查(对不存在路径也可能弹权限);无匹配返回空列表
**设计要点**:mtime 排序把「最近改过的文件」排前——agent 的工作集通常就是热文件;100 上限防列表淹没上下文。注意 Glob **默认不尊重 .gitignore**(与 Grep 相反;`CLAUDE_CODE_GLOB_NO_IGNORE=false` 才尊重)

### 3.2 Claude Code `Grep`
**输入 schema**:`pattern`、`path`、`glob`(如 `**/*.tsx`)或 `type`(如 `py`)文件过滤、`output_mode`(`files_with_matches` 默认 / `content` / `count`)、`-i` / `-n` / `-A` / `-B` / `-C` / `multiline`、`head_limit` / `offset`
**输出契约**:
- 基于 **ripgrep**(rg regex 语法,非 POSIX grep),默认**尊重 .gitignore**(直接传被忽略文件的路径仍可搜)
- `files_with_matches`:纯路径列表(最省上下文);`content`:文件路径 + 行号 + 内容;`count`:每文件计数 + 全部匹配总数(总数不受 head_limit/offset 截断影响)
- offset 越末尾 → `No entries at this offset`
**失败语义 / 未记载项**:默认结果条数上限的具体数字官方文档未记载(在分发工具描述里,版本相关);较新版本 macOS/Linux 上 Grep/Glob 可能默认缺席,改由 Bash 内嵌 ugrep/bfs 承担
**设计要点**:三种 output_mode 让「找文件 / 看上下文 / 统计密度」一个工具覆盖;默认 `files_with_matches` 落在最省上下文的模式——**先定位再精读**是默认工作流

### 3.3 codex 对应物:shell + rg
- 无专用工具;官方 prompt 明确引导:`"When searching for text or files, prefer using rg or rg --files respectively because rg is much faster than alternatives like grep."`
- 设计要点:搜索质量靠 prompt 约定,工具层零成本;代价是没有统一的输出上限/排序契约,截断退化为 exec_command 的 `max_output_tokens`

---

## 4. Task(CC)/ spawn_agent(codex)

### 4.1 Claude Code `Task`/`Agent` 工具(Task 于 v2.1.63 更名 `Agent`,`Task(...)` 仍为别名)

**输入 schema**
- `subagent_type`(必填;省略且无 `general-purpose` 可回退 → `subagent_type is required`)
- 任务 prompt 文本(主代理组装的委托消息,即子代理的全部任务上下文);`description`(短标签,3-5 词;官方文档参数表未单独记载,以分发工具描述为准)
- 可选:`model`(只接受别名,不接受完整 ID 或 `inherit`)、`effort`(v2.1.292+)、`name`、`isolation: worktree`、后台运行
- 子代理定义(frontmatter markdown 文件,body 即 system prompt):`name` + `description` 必填;`tools` / `disallowedTools` / `model` / `permissionMode` / `maxTurns` 等可选;位置优先级 managed > `--agents` CLI > `.claude/agents/`(项目)> `~/.claude/agents/`(用户)

**输出契约**
- 父代理拿到的是**子代理最终报告文本**:官方原文 "The parent doesn't see the subagent's intermediate tool calls or outputs, only that final result."
- 完成时附 agent ID 可 resume(SendMessage);报告过 output scanning(防指令注入)并带子代理输出 header;maxTurns 触顶标 partial
- 启动 Agent 调用本身不弹权限;子代理自己的工具调用逐个过权限规则

**上下文隔离语义**
- 官方原文:"Each subagent starts with a fresh, isolated context window. It doesn't see your conversation history, the skills you've already invoked, or the files Claude has already read."
- 初始上下文 = 自己的 system prompt + 任务消息 + 各级 CLAUDE.md + git 快照 + 预载 skills;**context window 大小按子代理自己的模型算,不随父**
- 并发上限 20;嵌套默认最深 3 层(环境变量可调);fork 类子代理是唯一继承父对话的例外

**设计要点**
- 官方场景原文:"Use one when a side task would flood your main conversation with search results, logs, or file contents you won't reference again"——本质是**上下文分区**:高吞吐读取发生在子窗口,只把结论压缩传回
- 官方同时警告:多个子代理各回详细报告同样消耗主上下文——**报告必须短**
- 委托即接口:子代理只拿到 prompt 不拿主对话,prompt 质量直接决定结果

### 4.2 codex 对应物:multi_agent(collab)
- **V1**(feature key `multi_agent`,标 Deprecated 但 default_enabled: true):`spawn_agent`(message/items、agent_type、fork_context、model、reasoning_effort)、`send_input`(target + message + interrupt)、`wait_agent`(targets + timeout_ms,默认 30000)、`resume_agent`、`close_agent`;受 `agent_max_depth` 限制
- **V2**(feature `multi_agent_v2`,默认关):`spawn_agent`(task_name + message)、`send_message`、`followup_task`、`interrupt_agent`、`list_agents`
- 设计要点:两代并存、V1 已弃用而 V2 未默认开,说明该机制仍在实验期;mini-agent 若做子代理,**CC 的「独立上下文 + 只回传最终报告」是更成熟的参照**

---

## 5. Write/Edit 的权限交互(什么时候触发确认)

### 5.1 Claude Code
- **只读工具(Read/Glob/Grep)免确认**——仅限工作目录 + additionalDirectories 内;范围外读要确认;网络路径(UNC/`/net`)有独立确认,allow 规则和 hook 都不能免
- **Edit/Write/NotebookEdit 在 default 模式每次确认**;「Yes, and don't ask again」对文件修改**只到会话结束,不落盘**(对比:Bash/WebFetch/WebSearch 的 don't-ask-again 永久写入仓库根 `.claude/settings.local.json`)
- `acceptEdits` 自动放行文件编辑 + `mkdir`/`touch`/`rm`/`rmdir`/`mv`/`cp`/`sed`,**仅限工作目录或 additionalDirectories 内**,且每个路径过 symlink 解析检查;范围外路径、protected paths(`.git`、`.claude`)、critical-path `rm` 仍弹
- 规则引擎:`allow` / `ask` / `deny` 三层,**固定求值顺序 deny → ask → allow,首个命中生效,specificity 不改变顺序**(窄 allow 切不掉宽 deny);跨层「任一 deny 则整体 deny」
- 规则语法要点:文件路径规则只认 `Read(path)` / `Edit(path)` 形态(`Write(path)`/`Glob(path)` 带路径**不参与匹配**);`Read` deny 同时挡 Edit/Write(含新建文件);`Edit` allow 同时授予同路径读;`Edit` 规则覆盖 Write/NotebookEdit
- settings 优先级(高→低,现行):managed > `--settings` > project local(`.claude/settings.local.json`)> shared project(`.claude/settings.json`)> user(`~/.claude/settings.json`)
- PreToolUse hook 在权限弹窗前运行,可 deny / 强制 ask / 免 ask;但 **hook 的 allow 不越过 deny/ask 规则**;hook exit code 2 在规则求值前直接拦
- 6 种 permission mode:`default`(每工具首次确认)/ `acceptEdits` / `plan`(只读,编辑阻止到计划批准)/ `auto`(后台 classifier 审核动作)/ `dontAsk`(把会弹窗的调用**自动拒绝**)/ `bypassPermissions`(仅隔离环境);`auto` 与 `bypassPermissions` 不能从 project/local settings 启用

### 5.2 codex:沙箱 + 审批策略
- **sandbox_mode**:`read-only`(枚举默认)/ `workspace-write` / `danger-full-access`;workspace-write 下 `[sandbox_workspace_write] network_access` 默认 false
- **approval_policy**:`untrusted` 已禁用(源码:`"approval_policy = \"untrusted\" is no longer supported"`);`on-request`(默认,alias `"on-failure"` 已并入)/ `granular` / `never`
- **触发审批的时机**(on-request + 沙箱下):未匹配规则、非危险、未请求越权的命令**直接在沙箱内静默放行,不弹窗**;只有显式 `require_escalated`(带 justification)、危险命令启发式(强制 `rm -f/-rf`、`sudo` 包裹等)、越出可写根才 Prompt
- **apply_patch 免确认条件**(`assess_patch_safety`):patch 全部目标路径(含 Move 的源和目标)在可写根内 + 沙箱可用 → AutoApprove 无需人工;`unless-trusted` 策略下任何 patch 都要人工确认
- **静态白名单**:execpolicy——Starlark `prefix_rule(pattern, decision="allow|prompt|forbidden")`,规则从 `$CODEX_HOME/rules/*.rules` 加载,shell 控制符切分后逐段判定

### 5.3 对照结论
- CC 的门是「**工具 × 参数 × 规则**」:每个工具调用过一遍规则引擎;读免写问;文件编辑的批准只活一个会话
- codex 的门是「**沙箱 × 路径 × 网络**」:默认沙箱内静默放行,只有越界(写根外 / 网络 / 危险命令 / 显式升级)才找人
- 共同底层原则(呼应 notes/stage-1):能静态枚举的能力空间用白名单/规则圈死(CC 的路径规则、codex 的可写根),不能枚举的(shell 任意能力)用时间点人工放行;两家都在把「确认」尽量前置为「空间约束」,人工只兜底

---

## 6. 对 mini-agent Go 实现的建议(研究员建议,非引用事实)

1. **Read**:2000 行/次默认 + 单行截断 + cat -n 行号 + offset/limit;超限不报死错,返回「已读部分 + 下一步指引(分页或改用 Grep)」
2. **Edit**:唯一 old_string 精确匹配 + read-before-edit 强制 + 三防呆(多命中报次数 / not found 回显 / old==new 拒绝);错误全部写成可执行指令
3. **Glob/Grep**:Grep 默认 `files_with_matches` + head_limit,Glob mtime 排序 + 上限 + truncation flag;两者一致用 ripgrep 语义
4. **Task**:独立 context(新会话),只回传最终报告文本;prompt 即全部上下文,报告必须短
5. **权限**:路径白名单圈读写,编辑类默认弹确认,deny 优先于 allow,文件编辑批准会话内有效
6. **通用**:所有工具失败走 tool_result(is_error)文本返回,不崩溃——错误是模型的世界新状态(notes/stage-1 已有此原则,这里是两家工业级佐证)

---

## 7. 来源

### Claude Code(官方文档,2026-11-16 抓取;行为标注了文档内版本号的以文档为准)
- 权限系统/规则语法/hook 交互:https://code.claude.com/docs/en/permissions.md
- permission modes:https://code.claude.com/docs/en/permission-modes.md
- settings 层级与优先级:https://code.claude.com/docs/en/settings.md
- 子代理与 Task/Agent 工具:https://code.claude.com/docs/en/sub-agents.md
- 工具行为与硬性数字(Read/Grep/Glob/Agent/Bash/Edit/Write):https://code.claude.com/docs/en/tools-reference.md
- 本机 Claude Code 运行实例随附 tool description(2026-11-16 观察版本):Read 的 2000 行默认/单行 2000 字符截断/cat -n 格式;Edit 的精确匹配/唯一性/replace_all/读前检查;Agent 的 description 参数。官方文档未见记载的三项(Agent `description` 参数、Read 行数制数字在现行文档页缺位、Grep 默认上限数字)以本项为准

### OpenAI codex CLI(源码 tag `rust-v0.169.0`,2026-11-13 release)
- 工具 schema 组装:https://github.com/openai/codex/blob/rust-v0.169.0/codex-rs/core/src/tools/spec_plan.rs
- exec_command schema:`codex-rs/core/src/tools/handlers/shell_spec.rs`(同 tag blob)
- apply_patch:crate `codex-rs/apply-patch/src/`(`parser.rs` / `file_update.rs` / `seek_sequence.rs` / `invocation.rs`)、handler `codex-rs/core/src/tools/handlers/apply_patch.rs`、grammar `codex-rs/core/assets/tools/apply_patch.lark`
- patch 安全判定:`codex-rs/core/src/safety.rs`
- 沙箱/审批配置类型:`codex-rs/protocol/src/config_types.rs`
- prompt 引证:`codex-rs/core/gpt_5_1_prompt.md`、`codex-rs/core/gpt-5.1-codex-max_prompt.md`、`codex-rs/core/templates/collab/experimental_prompt.md`
- 官方文档站 developers.openai.com/codex 现已 308 跳转 learn.chatgpt.com/docs;默认值以源码 `#[default]` 标注为准

### 未能核实项(汇总)
- CC:Grep 默认结果上限数字(文档未记载);Read 行数制数字在现行文档页缺位(只有 token 制),以分发工具描述为准
- codex:官方 config-reference 页未标 `approval_policy`/`sandbox_mode` 默认值,以源码为准
