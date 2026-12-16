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
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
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
	Usage       []UsageAuditEvent      `json:"usage"`
	UsageByKind []UsageTotal           `json:"usage_by_kind"`
	UsageNote   string                 `json:"usage_note"`
}

func ReadAudit(r io.Reader, sessionID string, turn int) (AuditReport, error) {
	report := AuditReport{Version: auditVersion, SessionID: sessionID, UserTurn: turn,
		UsageNote: "Input includes cache read and cache write tokens. Cost is unknown when rates or usage are unavailable."}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for line := 1; sc.Scan(); line++ {
		var row event
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			return report, fmt.Errorf("session line %d: %w", line, err)
		}
		var err error
		switch row.Type {
		case "request_audit":
			err = readAuditRow(row.Audit, turn, &report.Requests)
		case "compaction_audit":
			err = readAuditRow(row.Audit, turn, &report.Compactions)
		case "tool_audit":
			err = readAuditRow(row.Audit, turn, &report.Tools)
		case "usage_audit":
			err = readAuditRow(row.Audit, turn, &report.Usage)
		}
		if err != nil {
			return report, fmt.Errorf("session line %d: %w", line, err)
		}
	}
	report.UsageByKind = usageTotals(report.Usage)
	return report, sc.Err()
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
	if root == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return "", fmt.Errorf("invalid session ID or session directory")
	}
	canonical, err := config.CanonicalProject(cwd)
	if err != nil {
		return "", err
	}
	var matches []string
	var latest string
	var latestAt time.Time
	paths, err := projectSessionPaths(root, cwd, canonical)
	if err != nil {
		return "", err
	}
	for _, path := range paths {
		stem := auditID(path)
		if !strings.HasPrefix(stem, id) {
			continue
		}
		meta, ok := auditMeta(path)
		if !ok || !sessionMatches(meta, canonical) {
			continue
		}
		if id != "" && stem == id {
			return path, nil
		}
		matches = append(matches, path)
		if latest == "" || meta.StartedAt.After(latestAt) || meta.StartedAt.Equal(latestAt) && stem > auditID(latest) {
			latest, latestAt = path, *meta.StartedAt
		}
	}
	switch {
	case len(matches) == 0:
		return "", fmt.Errorf("no matching session for this project")
	case id == "":
		return latest, nil
	case len(matches) == 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("ambiguous session ID %q (%d matches)", id, len(matches))
	}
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
		if row.PrivateCaptureRef != "" {
			row.CaptureMode = CaptureRedacted
		}
		row.PrivateCaptureRef = ""
		row.RedactedEndpoint = RedactEndpoint(row.RedactedEndpoint)
		row.ConfigSources = redactSources(row.ConfigSources)
		row.InstructionSources = redactSources(row.InstructionSources)
		row.EffectiveOptions = nil
	}
	report.Tools = append([]ToolAuditEvent(nil), report.Tools...)
	for i := range report.Tools {
		report.Tools[i].RedactedArgs = nil
		report.Tools[i].MatchedRule = ""
		report.Tools[i].PersistErr = ""
	}
	return WriteAuditJSON(w, report)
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
