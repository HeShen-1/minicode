// Package i18n 提供零依赖的 en/zh 静态 UI 文案表（蓝图 §5.1）。
// 仅翻译面向用户的标签、提示与报错；工具名、事件键和代码标识符在双语下保持稳定英文。
package i18n

import (
	"fmt"
	"strings"
)

// Lang 表示界面显示语言；默认 en，独立于模型回答语言。
type Lang string

const (
	LangEN Lang = "en"
	LangZH Lang = "zh"
)

// ParseLang 严格解析界面语言标识，拒绝未知或空值，绝不静默回落。
func ParseLang(raw string) (Lang, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(LangEN):
		return LangEN, nil
	case string(LangZH):
		return LangZH, nil
	default:
		return "", fmt.Errorf("unknown language %q (valid: en|zh)", raw)
	}
}

// Messages 收纳交互界面所需的全部静态文案，按语言返回不可变值副本。
type Messages struct {
	InputPlaceholder          string
	KeyHintIdle               string
	KeyHintBusy               string
	KeyHintAtPicker           string
	KeyHintApproval           string
	KeyHintApprovalSession    string
	KeyHintApprovalNoRemember string

	StatusReady       string
	StatusThinking    string
	StatusRunning     string
	StatusWaitingPerm string
	StatusCompacting  string
	StatusInterrupted string
	StatusFailed      string
	StatusDenied      string
	StatusBudget      string

	QueuedPrefixFmt      string
	QueueFull            string
	QueueRestoreOverflow string

	PermTitle            string
	PermDeny             string
	PermOnce             string
	PermSession          string
	PermAlways           string
	PermCannotRemember   string
	PermDraftPreserved   string
	PermPersisted        string
	PermPersistFailedFmt string
	PermActionRead       string
	PermActionWrite      string
	PermActionExecute    string

	HiddenLinesFmt string
	DiffModified   string
	MoreRunningFmt string

	SlashHelp               string
	SlashLangChanged        string
	SlashLangUsage          string
	SlashCleared            string
	SlashClearedWithGrants  string
	SlashResumed            string
	SlashModelFmt           string
	SlashModelChangedFmt    string
	SlashCompacted          string
	SlashModeUsage          string
	SlashModeChangedFmt     string
	SlashMCPNone            string
	SlashInspectEmpty       string
	SlashHookUnavailableFmt string
	SlashGoodbye            string
	SlashUnknownFmt         string
	SlashBusyBlocked        string
	TurnInterrupted         string
	TurnFailedFmt           string
	TurnDenied              string
	TurnBudgetExceeded      string
	CompactedFmt            string
}

// For 返回指定语言的文案表；未识别值回落到默认英文表。
func For(lang Lang) Messages {
	if lang == LangZH {
		return zhMessages
	}
	return enMessages
}

var enMessages = Messages{
	InputPlaceholder:          "Ask anything... (/help for commands, @ for files)",
	KeyHintIdle:               "Enter send · Shift+Enter newline · Ctrl+C exit",
	KeyHintBusy:               "Esc cancel · Enter queue · Ctrl+C cancel",
	KeyHintAtPicker:           "Tab/Enter select · ↑↓ move · Esc close",
	KeyHintApproval:           "y once · n/Esc deny · s session · a always · Tab/Arrows + Enter",
	KeyHintApprovalSession:    "y once · n/Esc deny · s session · Tab/Arrows + Enter",
	KeyHintApprovalNoRemember: "y once · n/Esc deny · Tab/Arrows + Enter",

	StatusReady:       "ready",
	StatusThinking:    "thinking",
	StatusRunning:     "running",
	StatusWaitingPerm: "awaiting approval",
	StatusCompacting:  "compacting",
	StatusInterrupted: "interrupted",
	StatusFailed:      "failed",
	StatusDenied:      "denied",
	StatusBudget:      "budget exceeded",

	QueuedPrefixFmt:      "queued: %s",
	QueueFull:            "Follow-up already queued; keep editing or press Esc to cancel.",
	QueueRestoreOverflow: "Queued prompt kept separately; send or trim current draft first.",

	PermTitle:            "Approval required",
	PermDeny:             "Deny",
	PermOnce:             "Once",
	PermSession:          "Session",
	PermAlways:           "Always",
	PermCannotRemember:   "Session/Always unavailable for compound, redirected, or high-risk commands.",
	PermDraftPreserved:   "draft preserved",
	PermPersisted:        "saved to allowlist",
	PermPersistFailedFmt: "allowlist save failed: %s",
	PermActionRead:       "read",
	PermActionWrite:      "write",
	PermActionExecute:    "execute",

	HiddenLinesFmt: "+%d lines hidden · minicode inspect",
	DiffModified:   "modified",
	MoreRunningFmt: "+%d more running",

	SlashHelp: strings.Join([]string{
		"Commands:",
		"  /help             Show available commands",
		"  /new, /clear      Start a fresh conversation",
		"  /resume [id]      Resume a previous session",
		"  /model [name]     Show or switch active model",
		"  /compact          Compact conversation context",
		"  /mode [mode]      Show or switch mode (default|work|plan|yolo)",
		"  /mcp              Show MCP server status",
		"  /lang [en|zh]     Show or switch UI language",
		"  /inspect [turn]   Inspect recorded requests and usage",
		"  /exit, /quit      Exit minicode",
	}, "\n"),
	SlashLangChanged:        "UI language switched to English (en).",
	SlashLangUsage:          "Usage: /lang [en|zh]",
	SlashCleared:            "Conversation cleared.",
	SlashClearedWithGrants:  "Conversation cleared; session grants reset.",
	SlashResumed:            "Session resumed.",
	SlashModelFmt:           "Current model: %s",
	SlashModelChangedFmt:    "Model switched to %s.",
	SlashCompacted:          "Context compacted.",
	SlashModeUsage:          "Usage: /mode [default|work|plan|yolo]",
	SlashModeChangedFmt:     "Permission mode switched to %s.",
	SlashMCPNone:            "No MCP servers configured.",
	SlashInspectEmpty:       "No inspect records available.",
	SlashHookUnavailableFmt: "%s requires an active session host.",
	SlashGoodbye:            "Goodbye.",
	SlashUnknownFmt:         "Unknown command: %s (try /help)",
	SlashBusyBlocked:        "Wait for the active turn to finish or press Esc to cancel.",
	TurnInterrupted:         "Turn interrupted.",
	TurnFailedFmt:           "Turn failed: %s",
	TurnDenied:              "Stopped: permission denied.",
	TurnBudgetExceeded:      "Stopped: budget exceeded.",
	CompactedFmt:            "Compacted context: %d -> %d tokens",
}

var zhMessages = Messages{
	InputPlaceholder:          "输入问题…（/help 查看命令，@ 选择文件）",
	KeyHintIdle:               "Enter 发送 · Shift+Enter 换行 · Ctrl+C 退出",
	KeyHintBusy:               "Esc 中断 · Enter 排队 · Ctrl+C 中断",
	KeyHintAtPicker:           "Tab/Enter 选择 · ↑↓ 移动 · Esc 关闭",
	KeyHintApproval:           "y 仅本次 · n/Esc 拒绝 · s 本会话 · a 永久 · Tab/方向键 + Enter",
	KeyHintApprovalSession:    "y 仅本次 · n/Esc 拒绝 · s 本会话 · Tab/方向键 + Enter",
	KeyHintApprovalNoRemember: "y 仅本次 · n/Esc 拒绝 · Tab/方向键 + Enter",

	StatusReady:       "就绪",
	StatusThinking:    "思考中",
	StatusRunning:     "执行中",
	StatusWaitingPerm: "等待审批",
	StatusCompacting:  "压缩上下文",
	StatusInterrupted: "已中断",
	StatusFailed:      "失败",
	StatusDenied:      "已拒绝",
	StatusBudget:      "超出预算",

	QueuedPrefixFmt:      "已排队：%s",
	QueueFull:            "已有排队消息，可继续编辑或按 Esc 中断。",
	QueueRestoreOverflow: "已保留排队消息；当前草稿超出输入行数上限，请先发送或精简草稿。",

	PermTitle:            "需要权限确认",
	PermDeny:             "拒绝",
	PermOnce:             "仅本次",
	PermSession:          "本会话",
	PermAlways:           "永久允许",
	PermCannotRemember:   "复合、重定向或高危命令不支持「本会话 / 永久允许」。",
	PermDraftPreserved:   "草稿已保留",
	PermPersisted:        "已写入白名单",
	PermPersistFailedFmt: "白名单写入失败：%s",
	PermActionRead:       "读取",
	PermActionWrite:      "写入",
	PermActionExecute:    "执行",

	HiddenLinesFmt: "隐藏 %d 行 · minicode inspect",
	DiffModified:   "已修改",
	MoreRunningFmt: "另有 %d 个工具运行中",

	SlashHelp: strings.Join([]string{
		"可用命令：",
		"  /help             查看命令列表",
		"  /new, /clear      开启新对话",
		"  /resume [id]      恢复历史会话",
		"  /model [name]     查看或切换模型",
		"  /compact          手动压缩上下文",
		"  /mode [mode]      查看或切换模式（default|work|plan|yolo）",
		"  /mcp              查看 MCP 服务状态",
		"  /lang [en|zh]     查看或切换界面语言",
		"  /inspect [turn]   核查请求与用量记录",
		"  /exit, /quit      退出 minicode",
	}, "\n"),
	SlashLangChanged:        "界面语言已切换为中文（zh）。",
	SlashLangUsage:          "用法：/lang [en|zh]",
	SlashCleared:            "已开启新对话。",
	SlashClearedWithGrants:  "已开启新对话，本会话临时授权已清除。",
	SlashResumed:            "已恢复会话。",
	SlashModelFmt:           "当前模型：%s",
	SlashModelChangedFmt:    "模型已切换为 %s。",
	SlashCompacted:          "上下文已压缩。",
	SlashModeUsage:          "用法：/mode [default|work|plan|yolo]",
	SlashModeChangedFmt:     "权限模式已切换为 %s。",
	SlashMCPNone:            "未配置 MCP 服务。",
	SlashInspectEmpty:       "暂无可核查的请求记录。",
	SlashHookUnavailableFmt: "%s 需要完整会话宿主支持。",
	SlashGoodbye:            "已退出。",
	SlashUnknownFmt:         "未知命令：%s（输入 /help 查看）",
	SlashBusyBlocked:        "当前回合执行中，请等待完成或按 Esc 中断。",
	TurnInterrupted:         "本轮已中断。",
	TurnFailedFmt:           "本轮失败：%s",
	TurnDenied:              "已停止：权限被拒绝。",
	TurnBudgetExceeded:      "已停止：超出预算上限。",
	CompactedFmt:            "上下文已压缩：%d -> %d tokens",
}
