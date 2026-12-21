package sessions

import "time"

// AuditPosition 串联一次模型尝试及其关联的工具。编号从 1 开始，0 表示该层不适用；
// 重试增加 Attempt，新的模型轮次从 Attempt=1 开始。
type AuditPosition struct {
	SessionID string `json:"session_id"`
	UserTurn  int    `json:"user_turn"`
	ModelTurn int    `json:"model_turn"`
	Attempt   int    `json:"attempt"`
}

// CaptureMode 说明请求证据的来源和完整度，供 inspect 区分实际发送与预览。
type CaptureMode string

const (
	CaptureSummary    CaptureMode = "summary"    // 默认仅保留摘要与指纹。
	CaptureSent       CaptureMode = "sent"       // 捕获实际序列化发出的请求正文。
	CapturePreview    CaptureMode = "preview"    // 预览，未证实发送。
	CaptureRedacted   CaptureMode = "redacted"   // 捕获副本经过脱敏。
	CaptureUncaptured CaptureMode = "uncaptured" // 无请求正文证据。
)

// RequestAuditEvent 记录模型请求的可核查摘要（蓝图 §4）。指纹采用 SHA-256 十六进制；
// 配置与指令只记录来源，端点和生效选项必须先脱敏。鉴权头不得进入审计或捕获。
type RequestAuditEvent struct {
	AuditPosition
	CallKind           UsageCallKind  `json:"call_kind,omitempty"`
	SubagentCallID     string         `json:"subagent_call_id,omitempty"`
	Model              string         `json:"model"`
	RedactedEndpoint   string         `json:"redacted_endpoint"`
	ConfigSources      []string       `json:"config_sources"`
	InstructionSources []string       `json:"instruction_sources"`
	SystemPromptDigest string         `json:"system_prompt_digest"`
	SystemPromptBytes  int            `json:"system_prompt_bytes"`
	ToolSchemaNames    []string       `json:"tool_schema_names"`
	ToolSchemaDigest   string         `json:"tool_schema_digest"`
	MessageCount       int            `json:"message_count"`
	MessageOrder       []string       `json:"message_order"`    // 按发送顺序记录消息角色。
	AttachmentBytes    []int64        `json:"attachment_bytes"` // 每份已处理附件未经协议编码的字节数。
	EffectiveOptions   map[string]any `json:"effective_options"`
	CaptureMode        CaptureMode    `json:"capture_mode"`
	PrivateCaptureRef  string         `json:"private_capture_ref,omitempty"` // 显式启用时才引用本机私有捕获。
}

// AuditMessageRange 用压缩前的消息索引表达实际替换的半开区间 [From, To)。
type AuditMessageRange = span

// TokenCountSource 区分实测、估算和缺失的计数，避免 inspect 将预算估算当成供应商实测。
type TokenCountSource string

const (
	TokensMeasured  TokenCountSource = "measured"
	TokensEstimated TokenCountSource = "estimated"
	TokensUnknown   TokenCountSource = "unknown"
)

// CompactionAuditEvent 解释压缩为何发生及实际改写范围，失败保留原历史时 Replaced 为 nil。
type CompactionAuditEvent struct {
	AuditPosition
	TriggerReason           string             `json:"trigger_reason"`
	ThresholdTokens         int                `json:"threshold_tokens"`
	TokensBefore            int                `json:"tokens_before"`
	TokensAfter             int                `json:"tokens_after"`
	TokenCountSource        TokenCountSource   `json:"token_count_source"`
	Replaced                *AuditMessageRange `json:"replaced,omitempty"`
	PreservedToolCallGroups [][]string         `json:"preserved_tool_call_groups"` // 每组按原顺序列出调用 ID。
	SummaryStatus           string             `json:"summary_status"`
	Fallback                string             `json:"fallback,omitempty"`
}

// ToolTerminalStatus 区分执行失败、取消与权限拒绝，供重放和实时视图共用。
type ToolTerminalStatus string

const (
	ToolOK          ToolTerminalStatus = "ok"
	ToolFailed      ToolTerminalStatus = "failed"
	ToolInterrupted ToolTerminalStatus = "interrupted"
	ToolDenied      ToolTerminalStatus = "denied"
)

// ToolAuditEvent 用定位字段与 CallID 串联审批和工具终局。未派发的调用没有 StartedAt，
// FinishedAt 仍记录落槌时刻；字节数分别度量原始、回传模型及界面预览。
type ToolAuditEvent struct {
	AuditPosition
	CallID         string             `json:"call_id"`
	ToolName       string             `json:"tool_name"`
	RedactedArgs   map[string]any     `json:"redacted_args"`
	StartedAt      *time.Time         `json:"started_at,omitempty"`
	FinishedAt     time.Time          `json:"finished_at"`
	DurationMS     int64              `json:"duration_ms"`
	TerminalStatus ToolTerminalStatus `json:"terminal_status"`
	RawBytes       int64              `json:"raw_bytes"`
	RawBytesKnown  bool               `json:"raw_bytes_known"`
	TruncatedBytes int64              `json:"truncated_bytes"`
	PreviewBytes   int64              `json:"preview_bytes"`
	PermissionMode string             `json:"permission_mode"`
	MatchedRule    string             `json:"matched_rule,omitempty"`
	GrantScope     string             `json:"grant_scope,omitempty"` // deny | once | session | always；自动放行时留空。
	Persisted      bool               `json:"persisted"`
	PersistErr     string             `json:"persist_err,omitempty"`
}

// UsageCallKind 将主请求之外的消耗单列，避免漏记压缩、重试和续写。
type UsageCallKind string

const (
	UsageMain         UsageCallKind = "main"
	UsageCompact      UsageCallKind = "compact"
	UsageSubagent     UsageCallKind = "subagent"
	UsageRetry        UsageCallKind = "retry"
	UsageContinuation UsageCallKind = "continuation"
)

// UsageOutcome 保留失败与中断请求的记账事件。
type UsageOutcome string

const (
	UsageOK          UsageOutcome = "ok"
	UsageFailed      UsageOutcome = "failed"
	UsageInterrupted UsageOutcome = "interrupted"
)

// UsageCostStatus 避免把缺少费率或用量的请求误记为零费用。
type UsageCostStatus string

const (
	CostUnknown   UsageCostStatus = "unknown"
	CostEstimated UsageCostStatus = "estimated"
)

// UsageCost 仅在有费率依据时记估算值，同时保留来源、费率时间与币种。
type UsageCost struct {
	Status   UsageCostStatus `json:"status"`
	Amount   *float64        `json:"amount,omitempty"`
	Source   string          `json:"source,omitempty"`
	RateTime *time.Time      `json:"rate_time,omitempty"`
	Currency string          `json:"currency,omitempty"`
}

// UsageAuditEvent 记录单次物理请求的用量。Input 已包含 CacheRead 和 CacheWrite，
// 两个缓存字段用于拆分计费，不可再加到 Input。供应商未报告的计数用 nil 表示，
// 从而区分未知值与明确返回的 0。
type UsageAuditEvent struct {
	AuditPosition
	CallKind       UsageCallKind `json:"call_kind"`
	SubagentCallID string        `json:"subagent_call_id,omitempty"`
	Model          string        `json:"model"`
	Input          *int          `json:"input"`
	Output         *int          `json:"output"`
	CacheRead      *int          `json:"cache_read"`
	CacheWrite     *int          `json:"cache_write"`
	Cost           UsageCost     `json:"cost"`
	Outcome        UsageOutcome  `json:"outcome"`
}

// UndoAuditEvent 记录一次 /undo 工作区回滚的结果与受影响路径（仅含工作区相对路径，不含文件内容）。
type UndoAuditEvent struct {
	AuditPosition
	TargetTurn  int       `json:"target_turn"`
	Outcome     string    `json:"outcome"` // ok | conflict | failed
	Restored    []string  `json:"restored,omitempty"`
	Removed     []string  `json:"removed,omitempty"`
	Conflicts   []string  `json:"conflicts,omitempty"`
	HadCommands bool      `json:"had_commands"`
	FinishedAt  time.Time `json:"finished_at"`
}
