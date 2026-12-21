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
	InputPlaceholder           string
	KeyHintIdle                string
	KeyHintBusy                string
	KeyHintAtPicker            string
	KeyHintOptionPicker        string
	KeyHintEffortSlider        string
	KeyHintEffortSliderCompact string
	KeyHintApproval            string
	KeyHintApprovalSession     string
	KeyHintApprovalNoRemember  string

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

	SlashCommandsHeader       string
	SlashDescHelp             string
	SlashDescNew              string
	SlashDescResume           string
	SlashDescModel            string
	SlashDescProvider         string
	SlashDescEffort           string
	SlashDescCompact          string
	SlashDescMode             string
	SlashDescMCP              string
	SlashDescThinking         string
	SlashDescInspect          string
	SlashDescUndo             string
	SlashDescInit             string
	SlashDescAttach           string
	SlashDescPaste            string
	SlashDescExit             string
	SlashHelp                 string
	SlashThinkingUsage        string
	SlashThinkingOn           string
	SlashThinkingOff          string
	SlashCleared              string
	SlashClearedWithGrants    string
	SlashResumed              string
	SlashModelFmt             string
	SlashModelChangedFmt      string
	SlashProviderFmt          string
	SlashProviderChangedFmt   string
	SlashEffortUsage          string
	SlashEffortChangedFmt     string
	SlashCompacted            string
	SlashModeUsage            string
	SlashModeChangedFmt       string
	SlashMCPNone              string
	SlashMCPUsage             string
	SlashInspectEmpty         string
	SlashUndoUsage            string
	SlashUndone               string
	SlashUndoEmpty            string
	SlashUndoRestoredFmt      string
	SlashUndoLabelRestored    string
	SlashUndoLabelRemoved     string
	SlashUndoRemainingFmt     string
	SlashUndoCommandsWarn     string
	SlashUndoConflictFmt      string
	SlashUndoPartialFmt       string
	SlashUndoPlanBlocked      string
	SlashInitUsage            string
	SlashInitCancelled        string
	SlashInitViewportTooSmall string
	SlashHookUnavailableFmt   string
	SlashGoodbye              string
	SlashUnknownFmt           string
	SlashBusyBlocked          string
	TurnInterrupted           string
	TurnFailedFmt             string
	TurnDenied                string
	TurnBudgetExceeded        string
	CompactedFmt              string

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

	PickerLoading                   string
	PickerNoMatch                   string
	PickerTitleModel                string
	PickerTitleModelWithProviderFmt string
	PickerEmptyModel                string
	PickerTitleProvider             string
	PickerEmptyProvider             string
	PickerSwitchProviderLabel       string
	PickerSwitchProviderDesc        string
	PickerTitleEffort               string
	PickerTitleMode                 string
	PickerTitleResume               string
	PickerEmptyResume               string
	PickerTitleThinking             string
	PickerThinkingExpand            string
	PickerThinkingExpandDesc        string
	PickerThinkingOnDesc            string
	PickerThinkingOffDesc           string
	PickerTitleInit                 string
	InitOptUpdate                   string
	InitOptUpdateDesc               string
	InitOptOverwrite                string
	InitOptOverwriteDesc            string
	InitOptCancel                   string
	InitOptCancelDesc               string

	EffortCurrentTag string
	EffortDescOff    string
	EffortDescLow    string
	EffortDescMedium string
	EffortDescHigh   string
	EffortDescXHigh  string
	EffortDescMax    string

	ModeDescDefault string
	ModeDescWork    string
	ModeDescPlan    string
	ModeDescYolo    string

	ExitResumeHeader         string
	ExitResumeHeaderUsageFmt string
}

// For 返回指定语言的文案表；未识别值回落到默认英文表。
func For(lang Lang) Messages {
	if lang == LangZH {
		return zhMessages
	}
	return enMessages
}

var enMessages = Messages{
	InputPlaceholder:           "Ask anything... (/help for commands, @ for files)",
	KeyHintIdle:                "Enter send · Shift+Enter newline · Ctrl+C exit",
	KeyHintBusy:                "Esc cancel · Enter queue · Ctrl+C cancel",
	KeyHintAtPicker:            "Tab/Enter select · ↑↓ move · Esc close",
	KeyHintOptionPicker:        "↑↓ move · type filter · Enter select · Esc cancel",
	KeyHintEffortSlider:        "←/→ select · Enter confirm · Esc cancel",
	KeyHintEffortSliderCompact: "←/→ · Enter · Esc",
	KeyHintApproval:            "y once · n/Esc deny · s session · a always · Tab/Arrows + Enter",
	KeyHintApprovalSession:     "y once · n/Esc deny · s session · Tab/Arrows + Enter",
	KeyHintApprovalNoRemember:  "y once · n/Esc deny · Tab/Arrows + Enter",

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

	SlashCommandsHeader:       "Commands:",
	SlashDescHelp:             "Show available commands",
	SlashDescNew:              "Start a fresh conversation",
	SlashDescResume:           "Resume a previous session",
	SlashDescModel:            "Show or switch active model",
	SlashDescProvider:         "Show or switch active provider",
	SlashDescEffort:           "Show or switch thinking effort (off|low|medium|high|xhigh|max)",
	SlashDescCompact:          "Compact conversation context",
	SlashDescMode:             "Show or switch mode (default|work|plan|yolo)",
	SlashDescMCP:              "Show or manage MCP servers (reconnect|stop)",
	SlashDescThinking:         "Expand last thinking or toggle auto-expand (on|off)",
	SlashDescInspect:          "Inspect recorded requests and usage",
	SlashDescUndo:             "Roll back file edits from the last turn",
	SlashDescInit:             "Scan workspace and generate or update AGENTS.md",
	SlashDescAttach:           "Attach, list, or clear staged images",
	SlashDescPaste:            "Paste an image from the clipboard",
	SlashDescExit:             "Exit minicode",
	SlashThinkingUsage:        "Usage: /thinking [on|off]",
	SlashThinkingOn:           "Auto-expand thinking enabled.",
	SlashThinkingOff:          "Auto-expand thinking disabled (press Ctrl+O to expand).",
	SlashCleared:              "Conversation cleared.",
	SlashClearedWithGrants:    "Conversation cleared; session grants reset.",
	SlashResumed:              "Session resumed.",
	SlashModelFmt:             "Current model: %s",
	SlashModelChangedFmt:      "Model switched to %s.",
	SlashProviderFmt:          "Current provider: %s (%s)",
	SlashProviderChangedFmt:   "Provider switched to %s (%s).",
	SlashEffortUsage:          "Usage: /effort [off|low|medium|high|xhigh|max]",
	SlashEffortChangedFmt:     "Thinking effort switched to %s.",
	SlashCompacted:            "Context compacted.",
	SlashModeUsage:            "Usage: /mode [default|work|plan|yolo]",
	SlashModeChangedFmt:       "Permission mode switched to %s.",
	SlashMCPNone:              "No MCP servers configured.",
	SlashMCPUsage:             "Usage: /mcp [reconnect [name] | refresh [name] | stop <name|all>]",
	SlashInspectEmpty:         "No inspect records available.",
	SlashUndoUsage:            "Usage: /undo",
	SlashUndone:               "Rolled back last turn.",
	SlashUndoEmpty:            "Nothing to undo in this session.",
	SlashUndoRestoredFmt:      "Undid turn %d",
	SlashUndoLabelRestored:    "restored",
	SlashUndoLabelRemoved:     "removed",
	SlashUndoRemainingFmt:     "%d undoable turn(s) remaining",
	SlashUndoCommandsWarn:     "Note: shell command side effects from run_command were not rolled back.",
	SlashUndoConflictFmt:      "Undo aborted (no files modified) — conflicts in turn %d:",
	SlashUndoPartialFmt:       "Undo partially failed in turn %d (some files were already modified):",
	SlashUndoPlanBlocked:      "Undo is disabled in plan (read-only) mode. Switch mode with /mode work or /mode default first.",
	SlashInitUsage:            "Usage: /init [update|overwrite]",
	SlashInitCancelled:        "Cancelled /init; AGENTS.md was not modified.",
	SlashInitViewportTooSmall: "AGENTS.md already exists, and the terminal is too small to show the confirmation picker; enlarge the terminal or run /init update or /init overwrite.",
	SlashHookUnavailableFmt:   "%s requires an active session host.",
	SlashGoodbye:              "Goodbye.",
	SlashUnknownFmt:           "Unknown command: %s (try /help)",
	SlashBusyBlocked:          "Wait for the active turn to finish or press Esc to cancel.",
	TurnInterrupted:           "Turn interrupted.",
	TurnFailedFmt:             "Turn failed: %s",
	TurnDenied:                "Stopped: permission denied.",
	TurnBudgetExceeded:        "Stopped: budget exceeded.",
	CompactedFmt:              "Compacted context: %d -> %d tokens",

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

	PickerLoading:                   "Loading…",
	PickerNoMatch:                   "No matching options.",
	PickerTitleModel:                "Select model",
	PickerTitleModelWithProviderFmt: "Select model (provider: %s)",
	PickerEmptyModel:                "No configured models available.",
	PickerTitleProvider:             "Select provider",
	PickerEmptyProvider:             "No providers available.",
	PickerSwitchProviderLabel:       "⇄ Switch provider…",
	PickerSwitchProviderDesc:        "Open /provider selector",
	PickerTitleEffort:               "Thinking effort",
	PickerTitleMode:                 "Select permission mode",
	PickerTitleResume:               "Resume session",
	PickerEmptyResume:               "No previous sessions in this workspace.",
	PickerTitleThinking:             "Thinking display",
	PickerThinkingExpand:            "expand",
	PickerThinkingExpandDesc:        "Print last thinking block to scrollback",
	PickerThinkingOnDesc:            "Auto-expand thinking blocks",
	PickerThinkingOffDesc:           "Collapse thinking blocks (Ctrl+O to expand)",
	PickerTitleInit:                 "AGENTS.md already exists",
	InitOptUpdate:                   "Update existing",
	InitOptUpdateDesc:               "Read existing AGENTS.md, keep valid rules, update stale/missing facts",
	InitOptOverwrite:                "Overwrite from scratch",
	InitOptOverwriteDesc:            "Regenerate AGENTS.md from scratch (follows active permission mode)",
	InitOptCancel:                   "Cancel",
	InitOptCancelDesc:               "Exit /init without modifying AGENTS.md",

	EffortCurrentTag: "(current)",
	EffortDescOff:    "Disable extended thinking · fastest response",
	EffortDescLow:    "Light reasoning · quick Q&A and small edits",
	EffortDescMedium: "Balanced reasoning · everyday coding",
	EffortDescHigh:   "Deep reasoning · complex debugging and analysis",
	EffortDescXHigh:  "Extra-high reasoning · cross-module architecture",
	EffortDescMax:    "Maximum reasoning · deepest problem solving",

	ModeDescDefault: "Ask before writes and commands",
	ModeDescWork:    "Allow workspace writes; ask for commands",
	ModeDescPlan:    "Read-only exploration mode",
	ModeDescYolo:    "Auto-allow non-high-risk actions",

	ExitResumeHeader:         "Resume this session with:",
	ExitResumeHeaderUsageFmt: "Resume this session with (%d/%d tok):",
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
		{"/provider", m.SlashDescProvider},
		{"/effort", m.SlashDescEffort},
		{"/compact", m.SlashDescCompact},
		{"/mode", m.SlashDescMode},
		{"/mcp", m.SlashDescMCP},
		{"/thinking", m.SlashDescThinking},
		{"/inspect", m.SlashDescInspect},
		{"/undo", m.SlashDescUndo},
		{"/init", m.SlashDescInit},
		{"/attach", m.SlashDescAttach},
		{"/paste", m.SlashDescPaste},
		{"/exit", m.SlashDescExit},
	}
	// 与交互式斜杠菜单保持同一左对齐列宽（含最宽命令 /provider 与 /thinking: 9 + 4 = 13 列）。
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
