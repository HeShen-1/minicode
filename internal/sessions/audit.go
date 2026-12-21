package sessions

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

var (
	auditEscapeSeq     = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)
	safeSubagentCallID = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)
)

const auditVersion = 1

func auditProjectDir(cwd string) string {
	return fmt.Sprintf("project-%x", sha256.Sum256([]byte(cwd)))
}

func (r *Recorder) RequestAudit(e RequestAuditEvent) {
	e.RedactedEndpoint = RedactEndpoint(e.RedactedEndpoint)
	r.audit("request_audit", e)
}
func (r *Recorder) CompactionAudit(e CompactionAuditEvent) { r.audit("compaction_audit", e) }
func (r *Recorder) ToolAudit(e ToolAuditEvent)             { r.audit("tool_audit", e) }
func (r *Recorder) UsageAudit(e UsageAuditEvent)           { r.audit("usage_audit", e) }
func (r *Recorder) UndoAudit(e UndoAuditEvent)             { r.audit("audit_undo", e) }

func (r *Recorder) audit(kind string, value any) {
	payload, err := json.Marshal(value)
	if err != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.f != nil {
			r.failLocked(err)
		}
		return
	}
	r.emit(event{Type: kind, TS: time.Now(), Version: auditVersion, Audit: payload})
}

// RedactEndpoint retains the origin. Paths, queries and userinfo can contain credentials.
func RedactEndpoint(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}

type AuditReport struct {
	Version     int                    `json:"version"`
	SessionID   string                 `json:"session_id"`
	UserTurn    int                    `json:"user_turn,omitempty"`
	Requests    []RequestAuditEvent    `json:"requests"`
	Compactions []CompactionAuditEvent `json:"compactions"`
	Tools       []ToolAuditEvent       `json:"tools"`
	Undos       []UndoAuditEvent       `json:"undos,omitempty"`
	Usage       []UsageAuditEvent      `json:"usage"`
	UsageByKind []UsageTotal           `json:"usage_by_kind"`
	Warnings    []string               `json:"warnings,omitempty"`
	UsageNote   string                 `json:"usage_note"`
}

func ReadAudit(r io.Reader, sessionID string, turn int) (AuditReport, error) {
	report := AuditReport{Version: auditVersion, SessionID: sessionID, UserTurn: turn,
		UsageNote: "Input includes cache read and cache write tokens. Cost is unknown when rates or usage are unavailable."}
	reader := newEventReader(r)
	var row event
	for reader.next(&row) {
		var err error
		switch row.Type {
		case "request_audit":
			err = readAuditRow(row.Audit, turn, &report.Requests)
		case "compaction_audit":
			err = readAuditRow(row.Audit, turn, &report.Compactions)
		case "tool_audit":
			err = readAuditRow(row.Audit, turn, &report.Tools)
		case "audit_undo":
			err = readAuditRow(row.Audit, turn, &report.Undos)
		case "usage_audit":
			err = readAuditRow(row.Audit, turn, &report.Usage)
		}
		if err != nil {
			return report, fmt.Errorf("session line %d: %w", reader.line, err)
		}
	}
	report.UsageByKind = usageTotals(report.Usage)
	report.Warnings = reader.warnings
	return report, reader.err
}

type UsageTotal struct {
	CallKind   UsageCallKind `json:"call_kind"`
	Calls      int           `json:"calls"`
	Input      *int          `json:"input"`
	Output     *int          `json:"output"`
	CacheRead  *int          `json:"cache_read"`
	CacheWrite *int          `json:"cache_write"`
}

func usageTotals(rows []UsageAuditEvent) []UsageTotal {
	var totals []UsageTotal
	positions := make(map[UsageCallKind]int)
	for _, row := range rows {
		i, present := positions[row.CallKind]
		if !present {
			positions[row.CallKind] = len(totals)
			totals = append(totals, UsageTotal{CallKind: row.CallKind, Calls: 1, Input: row.Input,
				Output: row.Output, CacheRead: row.CacheRead, CacheWrite: row.CacheWrite})
			continue
		}
		total := &totals[i]
		total.Calls++
		total.Input = addKnown(total.Input, row.Input)
		total.Output = addKnown(total.Output, row.Output)
		total.CacheRead = addKnown(total.CacheRead, row.CacheRead)
		total.CacheWrite = addKnown(total.CacheWrite, row.CacheWrite)
	}
	return totals
}

func addKnown(a, b *int) *int {
	if a == nil || b == nil {
		return nil
	}
	total := *a + *b
	return &total
}

func readAuditRow[T interface{ position() AuditPosition }](payload json.RawMessage, turn int, rows *[]T) error {
	var row T
	if err := json.Unmarshal(payload, &row); err != nil {
		return err
	}
	if turn == 0 || row.position().UserTurn == turn {
		*rows = append(*rows, row)
	}
	return nil
}

func (p AuditPosition) position() AuditPosition { return p }

// FindAuditSession supports opaque IDs and legacy session files. Validate cwd even
// for legacy files whose directory slug may collide with another project.
func FindAuditSession(root, cwd, id string) (string, error) {
	if id != "" {
		return ResolvePath(root, cwd, id)
	}
	paths, err := sessionPaths(root, cwd)
	if err != nil {
		return "", err
	}
	if path := latestPath(paths, ""); path != "" {
		return path, nil
	}
	return "", fmt.Errorf("no matching session for this project")
}

func auditID(path string) string { return strings.TrimSuffix(filepath.Base(path), ".jsonl") }

func auditMeta(path string) (event, bool) {
	var row event
	f, err := os.Open(path)
	if err != nil {
		return row, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &row) != nil {
		return row, false
	}
	return row, row.Type == "session_meta" && row.StartedAt != nil
}

// ExportRedacted emits audit metadata only. It excludes transcript content,
// caller-controlled rule text, argument values, and local capture references.
func ExportRedacted(w io.Writer, report AuditReport) error {
	report.Requests = append([]RequestAuditEvent(nil), report.Requests...)
	for i := range report.Requests {
		row := &report.Requests[i]
		row.CallKind = redactCallKind(row.CallKind)
		row.SubagentCallID = redactOpaqueCallID(row.SubagentCallID)
		if row.PrivateCaptureRef != "" {
			row.CaptureMode = CaptureRedacted
		}
		row.PrivateCaptureRef = ""
		row.RedactedEndpoint = RedactEndpoint(row.RedactedEndpoint)
		row.ConfigSources = redactSources(row.ConfigSources)
		row.InstructionSources = redactSources(row.InstructionSources)
		row.EffectiveOptions = nil
	}
	report.Usage = append([]UsageAuditEvent(nil), report.Usage...)
	for i := range report.Usage {
		report.Usage[i].CallKind = redactCallKind(report.Usage[i].CallKind)
		report.Usage[i].SubagentCallID = redactOpaqueCallID(report.Usage[i].SubagentCallID)
	}
	report.UsageByKind = append([]UsageTotal(nil), report.UsageByKind...)
	for i := range report.UsageByKind {
		report.UsageByKind[i].CallKind = redactCallKind(report.UsageByKind[i].CallKind)
	}
	report.Tools = append([]ToolAuditEvent(nil), report.Tools...)
	for i := range report.Tools {
		report.Tools[i].CallID = redactOpaqueCallID(report.Tools[i].CallID)
		report.Tools[i].RedactedArgs = nil
		report.Tools[i].MatchedRule = ""
		report.Tools[i].PersistErr = ""
	}
	if len(report.Compactions) > 0 {
		compactions := make([]CompactionAuditEvent, len(report.Compactions))
		for i, c := range report.Compactions {
			if len(c.PreservedToolCallGroups) > 0 {
				groups := make([][]string, len(c.PreservedToolCallGroups))
				for j, grp := range c.PreservedToolCallGroups {
					clean := make([]string, len(grp))
					for k, id := range grp {
						clean[k] = redactOpaqueCallID(id)
					}
					groups[j] = clean
				}
				c.PreservedToolCallGroups = groups
			}
			compactions[i] = c
		}
		report.Compactions = compactions
	}
	if len(report.Undos) > 0 {
		undos := make([]UndoAuditEvent, len(report.Undos))
		for i, u := range report.Undos {
			undos[i] = redactUndoAudit(u)
		}
		report.Undos = undos
	}
	return WriteAuditJSON(w, report)
}

var safeUndoConflictReasons = map[string]bool{
	"file exceeded checkpoint size limit":       true,
	"turn exceeded checkpoint memory budget":    true,
	"turn exceeded checkpoint file count limit": true,
	"workspace root changed":                    true,
	"intermediate path is a symlink":            true,
	"replaced by symlink":                       true,
	"file removed externally":                   true,
	"not a regular file":                        true,
	"permissions modified externally":           true,
	"modified externally":                       true,
	"cannot inspect file":                       true,
	"cannot read file":                          true,
	"not applied after earlier failure":         true,
	"restore failed":                            true,
}

func redactUndoAudit(u UndoAuditEvent) UndoAuditEvent {
	u.Outcome = redactAuditOutcome(u.Outcome)
	u.Restored = redactAuditPaths(u.Restored)
	u.Removed = redactAuditPaths(u.Removed)
	u.Conflicts = redactAuditConflicts(u.Conflicts)
	return u
}

func redactCallKind(kind UsageCallKind) UsageCallKind {
	switch kind {
	case "", UsageMain, UsageCompact, UsageSubagent, UsageRetry, UsageContinuation:
		return kind
	default:
		return "[redacted]"
	}
}

// redactOpaqueCallID 仅放行安全的不透明调用标识（无空白、控制字符或路径分隔符），
// 防止伪造或污染的调用 ID（含 tools[].call_id 与 subagent_call_id）通过 --export 泄露或注入终端控制序列。
func redactOpaqueCallID(id string) string {
	if id == "" {
		return ""
	}
	if len(id) > 128 || strings.Contains(id, "..") || !safeSubagentCallID.MatchString(id) {
		return "[redacted]"
	}
	return id
}

func redactAuditOutcome(raw string) string {
	switch raw {
	case "", "ok", "conflict", "failed":
		return raw
	default:
		return "[redacted]"
	}
}

func redactAuditPaths(src []string) []string {
	if len(src) == 0 {
		return slices.Clone(src)
	}
	out := make([]string, len(src))
	for i, s := range src {
		out[i] = redactAuditPath(s)
	}
	return out
}

func redactAuditPath(raw string) string {
	if isSafeRelativeAuditPath(raw) {
		return raw
	}
	return "[redacted]"
}

func isSafeRelativeAuditPath(p string) bool {
	if p == "" || strings.TrimSpace(p) != p {
		return false
	}
	if sanitizeAuditText(p) != p {
		return false
	}
	if strings.ContainsAny(p, "()") || isAbsoluteAuditPath(p) {
		return false
	}
	if p == "." {
		return true
	}
	return filepath.IsLocal(filepath.FromSlash(p))
}

func isAbsoluteAuditPath(p string) bool {
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return true
	}
	// 同时拦截 Windows 盘符绝对路径（如 C:\... 或 C:/...），避免跨平台导出泄露本机目录。
	if len(p) >= 2 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' {
		return true
	}
	return false
}

func redactAuditConflicts(src []string) []string {
	if len(src) == 0 {
		return slices.Clone(src)
	}
	out := make([]string, len(src))
	for i, s := range src {
		out[i] = redactAuditConflict(s)
	}
	return out
}

// redactAuditConflict 严格采用白名单收敛冲突条目：仅放行「安全工作区相对路径 + 已知原因码」或纯已知原因码；
// 含绝对路径、嵌套括号、控制字符或任意原始报错文本的一律整条替换为 "[redacted]"。
func redactAuditConflict(raw string) string {
	if safeUndoConflictReasons[raw] {
		return raw
	}
	idx := strings.LastIndex(raw, " (")
	if idx <= 0 || !strings.HasSuffix(raw, ")") {
		return "[redacted]"
	}
	pathPart := raw[:idx]
	reasonPart := raw[idx+2 : len(raw)-1]
	if !safeUndoConflictReasons[reasonPart] || !isSafeRelativeAuditPath(pathPart) {
		return "[redacted]"
	}
	return pathPart + " (" + reasonPart + ")"
}

// sanitizeAuditText 剥离 ANSI 转义序列并替换控制/换行符，防止审计脱敏导出注入终端控制字符。
func sanitizeAuditText(s string) string {
	stripped := auditEscapeSeq.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return ' '
		}
		return r
	}, stripped)
}

func redactSources(sources []string) []string {
	out := make([]string, len(sources))
	for i, source := range sources {
		out[i] = filepath.Base(source)
	}
	return out
}

func WriteAuditJSON(w io.Writer, report AuditReport) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

// WritePrivateCapture writes a serialized request body only, excluding HTTP headers.
func WritePrivateCapture(path string, body []byte) error {
	if !json.Valid(body) {
		return errors.New("capture requires a JSON body")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(body)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}
