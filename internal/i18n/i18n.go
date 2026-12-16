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
	StatusStreaming   string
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

	ThinkingLiveFmt    string
	ThoughtDoneFmt     string
	ThoughtExpandHint  string
	ThoughtExpandEmpty string

	SlashCommandsHeader     string
	SlashDescHelp           string
	SlashDescNew            string
	SlashDescResume         string
	SlashDescModel          string
	SlashDescCompact        string
	SlashDescMode           string
	SlashDescMCP            string
	SlashDescLang           string
	SlashDescThinking       string
	SlashDescInspect        string
	SlashDescAttach         string
	SlashDescPaste          string
	SlashDescExit           string
	SlashHelp               string
	SlashLangChanged        string
	SlashLangUsage          string
	SlashThinkingUsage      string
	SlashThinkingOn         string
	SlashThinkingOff        string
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

	AttachLabel            string
	AttachClearHint        string
	AttachLoading          string
	AttachCleared          string
	AttachNone             string
	AttachRemovedFmt       string
	AttachUsage            string
	AttachPasteUsage       string
	AttachDefaultPrompt    string
	AttachTooManyFmt       string
	AttachTotalBytesFmt    string
	AttachNoClipboardTool  string
	AttachNoClipboardImage string
	AttachTimeout          string
	AttachTooLarge         string
	AttachTooManyPixels    string
	AttachUnsupported      string
	AttachPathInvalid      string
	AttachRemoveRangeFmt   string
	AttachFailedFmt        string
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
	StatusStreaming:   "streaming",
	StatusRunning:     "running",
	StatusWaitingPerm: "awaiting approval",
	StatusCompacting:  "compacting",
	StatusInterrupted: "interrupted",
	StatusFailed:      "failed",
	StatusDenied:      "denied",
	StatusBudget:      "budget exceeded",

	QueuedPrefixFmt:      "queued: %s",
	QueueFull:            "Follow-up already queued; keep editing or press Esc to cancel.",
	QueueRestoreOverflow: "retained draft (Enter on empty to send · Esc to discard): %s",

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

	ThinkingLiveFmt:    "Thinking… (%s)",
	ThoughtDoneFmt:     "thought %s",
	ThoughtExpandHint:  "Ctrl+O expand",
	ThoughtExpandEmpty: "No thinking content to expand yet.",

	SlashCommandsHeader:     "Commands:",
	SlashDescHelp:           "Show available commands",
	SlashDescNew:            "Start a fresh conversation",
	SlashDescResume:         "Resume a previous session",
	SlashDescModel:          "Show or switch active model",
	SlashDescCompact:        "Compact conversation context",
	SlashDescMode:           "Show or switch mode (default|work|plan|yolo)",
	SlashDescMCP:            "Show MCP server status",
	SlashDescLang:           "Show or switch UI language",
	SlashDescThinking:       "Expand last thinking or toggle auto-expand (on|off)",
	SlashDescInspect:        "Inspect recorded requests and usage",
	SlashDescAttach:         "Attach, list, or clear staged images",
	SlashDescPaste:          "Paste an image from the clipboard",
	SlashDescExit:           "Exit minicode",
	SlashLangChanged:        "UI language switched to English (en).",
	SlashLangUsage:          "Usage: /lang [en|zh]",
	SlashThinkingUsage:      "Usage: /thinking [on|off]",
	SlashThinkingOn:         "Auto-expand thinking enabled.",
	SlashThinkingOff:        "Auto-expand thinking disabled (press Ctrl+O to expand).",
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

	AttachLabel:            "attachments",
	AttachClearHint:        "/attach clear",
	AttachLoading:          "attaching image…",
	AttachCleared:          "Cleared staged attachments.",
	AttachNone:             "No staged attachments.",
	AttachRemovedFmt:       "Removed attachment #%d.",
	AttachUsage:            "Usage: /attach <path> | rm <n> | clear",
	AttachPasteUsage:       "Usage: /paste (or Ctrl+V / Alt+V)",
	AttachDefaultPrompt:    "Please analyze the attached image(s).",
	AttachTooManyFmt:       "Too many attachments: max %d per turn.",
	AttachTotalBytesFmt:    "Total attachment size exceeds %s per turn.",
	AttachNoClipboardTool:  "No clipboard image tool available; use /attach <path> or @path.",
	AttachNoClipboardImage: "Clipboard does not contain an image.",
	AttachTimeout:          "Timed out reading or decoding image.",
	AttachTooLarge:         "Image exceeds size limit.",
	AttachTooManyPixels:    "Image dimensions exceed 64 MP safety limit.",
	AttachUnsupported:      "Unsupported or invalid image.",
	AttachPathInvalid:      "Invalid image file path.",
	AttachRemoveRangeFmt:   "Attachment index #%d out of range (1-%d).",
	AttachFailedFmt:        "Failed to attach image: %s",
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
	StatusStreaming:   "输出中",
	StatusRunning:     "执行中",
	StatusWaitingPerm: "等待审批",
	StatusCompacting:  "压缩上下文",
	StatusInterrupted: "已中断",
	StatusFailed:      "失败",
	StatusDenied:      "已拒绝",
	StatusBudget:      "超出预算",

	QueuedPrefixFmt:      "已排队：%s",
	QueueFull:            "已有排队消息，可继续编辑或按 Esc 中断。",
	QueueRestoreOverflow: "已暂存草稿（空行按 Enter 发送 · Esc 丢弃）：%s",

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

	ThinkingLiveFmt:    "思考中… (%s)",
	ThoughtDoneFmt:     "思考 %s",
	ThoughtExpandHint:  "Ctrl+O 展开",
	ThoughtExpandEmpty: "暂无可展开的思考内容。",

	SlashCommandsHeader:     "可用命令：",
	SlashDescHelp:           "查看命令列表",
	SlashDescNew:            "开启新对话",
	SlashDescResume:         "恢复历史会话",
	SlashDescModel:          "查看或切换模型",
	SlashDescCompact:        "手动压缩上下文",
	SlashDescMode:           "查看或切换模式（default|work|plan|yolo）",
	SlashDescMCP:            "查看 MCP 服务状态",
	SlashDescLang:           "查看或切换界面语言",
	SlashDescThinking:       "展开上次思考或开关自动展开（on|off）",
	SlashDescInspect:        "核查请求与用量记录",
	SlashDescAttach:         "附加、查看或清除待发送图片",
	SlashDescPaste:          "从剪贴板粘贴图片",
	SlashDescExit:           "退出 minicode",
	SlashLangChanged:        "界面语言已切换为中文（zh）。",
	SlashLangUsage:          "用法：/lang [en|zh]",
	SlashThinkingUsage:      "用法：/thinking [on|off]",
	SlashThinkingOn:         "已开启思考自动展开。",
	SlashThinkingOff:        "已关闭思考自动展开（按 Ctrl+O 可手动展开）。",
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

	AttachLabel:            "附件",
	AttachClearHint:        "/attach clear",
	AttachLoading:          "正在读取图片…",
	AttachCleared:          "已清空待发送图片。",
	AttachNone:             "当前没有待发送图片。",
	AttachRemovedFmt:       "已移除第 %d 个附件。",
	AttachUsage:            "用法：/attach <path> | rm <n> | clear",
	AttachPasteUsage:       "用法：/paste（或 Ctrl+V / Alt+V）",
	AttachDefaultPrompt:    "请查看并分析附件图片。",
	AttachTooManyFmt:       "附件数量超出上限：单轮最多 %d 张。",
	AttachTotalBytesFmt:    "单轮附件总大小超出 %s 上限。",
	AttachNoClipboardTool:  "未检测到可用的剪贴板读图工具，请改用 /attach <path> 或 @path。",
	AttachNoClipboardImage: "剪贴板中没有可用图片。",
	AttachTimeout:          "读取或解码图片超时。",
	AttachTooLarge:         "图片大小超出限制。",
	AttachTooManyPixels:    "图片像素超过 6400 万安全上限。",
	AttachUnsupported:      "不支持或无效的图片格式。",
	AttachPathInvalid:      "无效的图片文件路径。",
	AttachRemoveRangeFmt:   "附件编号 #%d 超出范围（1-%d）。",
	AttachFailedFmt:        "附加图片失败：%s",
}

func init() {
	enMessages.SlashHelp = buildSlashHelp(enMessages)
	zhMessages.SlashHelp = buildSlashHelp(zhMessages)
}

func buildSlashHelp(m Messages) string {
	type row struct {
		cmd  string
		desc string
	}
	rows := []row{
		{"/help", m.SlashDescHelp},
		{"/new", m.SlashDescNew},
		{"/resume", m.SlashDescResume},
		{"/model", m.SlashDescModel},
		{"/compact", m.SlashDescCompact},
		{"/mode", m.SlashDescMode},
		{"/mcp", m.SlashDescMCP},
		{"/lang", m.SlashDescLang},
		{"/thinking", m.SlashDescThinking},
		{"/inspect", m.SlashDescInspect},
		{"/attach", m.SlashDescAttach},
		{"/paste", m.SlashDescPaste},
		{"/exit", m.SlashDescExit},
	}
	// 与交互式斜杠菜单保持同一左对齐列宽（含最宽别名 /language 9 + 4 = 13 列）。
	const colW = 13
	lines := make([]string, 0, len(rows)+1)
	lines = append(lines, m.SlashCommandsHeader)
	for _, r := range rows {
		pad := colW - len(r.cmd)
		if pad < 1 {
			pad = 1
		}
		lines = append(lines, "  "+r.cmd+strings.Repeat(" ", pad)+r.desc)
	}
	return strings.Join(lines, "\n")
}
