// Package permission 是权限四档决策层(#17):default / work / plan / yolo,
// 加项目配置规则(allow/deny 命令前缀、protect_paths 禁写 glob)。
//
// 核心是纯函数 Decide(mode, rules, request) → allow/ask/deny(crush 的 Request
// 流水线形状):工具自报 action(read/write/execute),权限粒度跟着工具声明走,
// 本包不知道工具细节。fail-safe 是贯穿原则:任何拿不准的东西(未知动作、未知
// 档位、切分失败)一律降级为问或拒,绝不静默放行(codex execpolicy 哲学)。
//
// 决策顺序(#14 决议 + CC 语义):deny 规则 > 危险黑名单(恒问)> 档位逻辑;
// deny 永远压过 allow,窄 allow 钻不进宽 deny。
package permission

import "fmt"

// Mode 权限档位。四档语义(#14 spec):
//   - default:文件操作圈死工作目录自动放行,安全只读子集以外的命令逐条问人
//   - work:文件自动 + 白名单命令自动,越界才问
//   - plan:只读探索——读与只读命令自动,一切写直接拒
//   - yolo:全自动,仅危险黑名单拦(拦 = 恒问,不是自动拒)
type Mode string

const (
	ModeDefault Mode = "default"
	ModeWork    Mode = "work"
	ModePlan    Mode = "plan"
	ModeYolo    Mode = "yolo"
)

// ParseMode 解析 CLI --mode 传入的档位名;非法值显式报错,不静默回落。
func ParseMode(s string) (Mode, error) {
	switch Mode(s) {
	case ModeDefault, ModeWork, ModePlan, ModeYolo:
		return Mode(s), nil
	}
	return "", fmt.Errorf("未知权限档位 %q(合法: default|work|plan|yolo)", s)
}

// NextMode 四档循环切换(#24 Shift+Tab):default → work → plan → yolo → default。
// 纯函数:REPL 拿当前档位喂进来,拿返回值 SetMode。未知档位回 default(fail-safe,
// 循环永远落在合法四档内)。
func NextMode(m Mode) Mode {
	switch m {
	case ModeDefault:
		return ModeWork
	case ModeWork:
		return ModePlan
	case ModePlan:
		return ModeYolo
	default:
		return ModeDefault
	}
}

// Action 动作类型,由工具自报(crush 形状):read_file→read,write_file→write,
// run_command→execute。权限粒度跟着工具声明走,permission 包不懂工具。
type Action string

const (
	ActionRead    Action = "read"
	ActionWrite   Action = "write"
	ActionExecute Action = "execute"
	ActionNetwork Action = "network"
)

// Decision 三值决策:allow(自动放行)/ ask(问人)/ deny(直接拒)。
type Decision string

const (
	Allow Decision = "allow"
	Ask   Decision = "ask"
	Deny  Decision = "deny"
)

// Request 一次工具调用的权限请求。
// 文件类工具填 AbsPath(grant 身份用)与 RelPath(protect_paths 匹配用);
// 命令类工具填 Command 原始完整命令(切分在包内做,调用方不预切)。
type Request struct {
	Tool    string
	Action  Action
	AbsPath string
	RelPath string
	Command string
	Host    string // 网络规则仅匹配主机名，展示用脱敏 URL 放在 RelPath。
	MCP     bool   // MCP 不继承 shell 授权。
	Trusted bool   // 仅对 MCP 整个服务器的显式信任生效。
	// Diff 是展示用的变更预览(v3 权限模态):write/edit 在问询前算好,
	// 上层只负责渲染,不再自己读文件。空 = 没有 diff 可展示。
	Diff string
	// OldText/NewText 是变更前后原文(#50 全屏查看器):折叠过的 Diff 文本
	// 恢复不出被跳过行的行号,z 展开也无从谈起,查看器必须从原文重渲染。
	// 两者皆空 = 生产方只给了展示文本,查看器退回文本模式。
	OldText string
	NewText string
}

// Rules 是 .minicode.toml [permissions] 解析出的规则集。
// 命令规则为前缀匹配(词边界:规则 "ls" 命中 "ls -la",不命中 "lsblk");
// ProtectPaths 为禁写 glob(命中即拒写,任何档位含 yolo);读不受规则限制。
type Rules struct {
	AllowHosts    []string
	DenyHosts     []string
	AllowCommands []string
	DenyCommands  []string
	ProtectPaths  []string
	// GrantScopeTools 覆盖「工具+子命令」归一表(见 subcommand.go):nil/空 =
	// 内置默认表。配置口是 [permissions].grant_scope_tools;完全替换,不与默认表合并。
	GrantScopeTools []string
}

// Decide 纯函数:mode + rules + request → allow/ask/deny。
// 想知道"为什么"用 DecideDetail;本签名是 #17 契约,保持三参。
func Decide(mode Mode, rules Rules, req Request) Decision {
	d, _ := DecideDetail(mode, rules, req)
	return d
}

// DecideDetail 在决策外附上人话原因(REPL 确认行与工具报错都拿它当文案)。
func DecideDetail(mode Mode, rules Rules, req Request) (Decision, string) {
	switch req.Action {
	case ActionNetwork:
		return decideNetwork(rules, req.Host)
	case ActionRead:
		// 读默认全开(#14):圈死工作目录由工具层负责,这里不再设门。
		return Allow, "读操作默认放行"
	case ActionWrite:
		if pat, hit := matchProtect(rules.ProtectPaths, req.RelPath, req.AbsPath); hit {
			return Deny, fmt.Sprintf("路径命中 protect_paths 规则 %q,禁止写入", pat)
		}
		if mode == ModePlan {
			return Deny, "plan 档只读:一切写操作直接拒绝,先出计划再动手"
		}
		if mode != ModeDefault && mode != ModeWork && mode != ModeYolo {
			return Ask, fmt.Sprintf("未知权限档位 %q,按需确认(fail-safe)", mode)
		}
		return Allow, "文件操作在工作目录内,自动放行"
	case ActionExecute:
		return decideExecute(mode, rules, req)
	default:
		return Ask, fmt.Sprintf("未知动作 %q,降级为人工确认(fail-safe)", req.Action)
	}
}
