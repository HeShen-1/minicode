package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/sessions"
)

func TestInspectRendersUndoAuditSectionAndPreservesNoUndoOutput(t *testing.T) {
	ts := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	// 无 undo 记录时输出完全保持既有格式（不含 Undos 段也不含 0 undos）。
	var plain bytes.Buffer
	noUndo := sessions.AuditReport{
		Version:   1,
		SessionID: "sess-plain",
		UsageNote: "note",
	}
	if err := writeInspection(&plain, noUndo); err != nil {
		t.Fatalf("writeInspection(noUndo): %v", err)
	}
	if strings.Contains(plain.String(), "Undos") || strings.Contains(plain.String(), "undos") {
		t.Fatalf("session without undos must preserve legacy output:\n%s", plain.String())
	}

	// 有 undo 记录时（含 conflict 与 ok），CLI inspect 人类可读视图与 --json 均准确呈现。
	home := t.TempDir()
	base := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MINI_AGENT_DIR", base)

	rec := sessions.New(sessions.Dir())
	rec.OpenAudited(sessions.Meta{Cwd: base, StartedAt: ts, Model: "test-model"})
	id := strings.TrimSuffix(filepath.Base(rec.Path()), ".jsonl")
	rec.UndoAudit(sessions.UndoAuditEvent{
		AuditPosition: sessions.AuditPosition{SessionID: id, UserTurn: 1},
		TargetTurn:    1,
		Outcome:       "conflict",
		Conflicts:     []string{"dirty.txt (modified externally)"},
		HadCommands:   false,
		FinishedAt:    ts,
	})
	rec.UndoAudit(sessions.UndoAuditEvent{
		AuditPosition: sessions.AuditPosition{SessionID: id, UserTurn: 2},
		TargetTurn:    1,
		Outcome:       "ok",
		Restored:      []string{"a.txt"},
		Removed:       []string{"created.txt"},
		HadCommands:   true,
		FinishedAt:    ts.Add(time.Second),
	})
	rec.Close()

	var human bytes.Buffer
	cmd := newInspectCommand()
	cmd.SetOut(&human)
	cmd.SetArgs([]string{id})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("inspect %s: %v", id, err)
	}
	out := human.String()
	for _, want := range []string{
		"2 undos",
		"Undos (2)",
		"target_turn=1 outcome=conflict",
		`Conflicts ["dirty.txt (modified externally)"]`,
		"target_turn=1 outcome=ok",
		"had_commands=true",
		`Restored ["a.txt"]`,
		`Removed ["created.txt"]`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("inspect output missing %q:\n%s", want, out)
		}
	}

	var jsonOut bytes.Buffer
	exportPath := filepath.Join(home, "redacted.json")
	jsonCmd := newInspectCommand()
	jsonCmd.SetOut(&jsonOut)
	jsonCmd.SetArgs([]string{id, "--json", "--export", exportPath})
	if err := jsonCmd.Execute(); err != nil {
		t.Fatalf("inspect --json --export: %v", err)
	}
	var parsed sessions.AuditReport
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal inspect json: %v", err)
	}
	if len(parsed.Undos) != 2 || parsed.Undos[0].Outcome != "conflict" || parsed.Undos[1].Outcome != "ok" {
		t.Fatalf("unexpected JSON Undos: %+v", parsed.Undos)
	}
	exported, err := os.ReadFile(exportPath)
	if err != nil || !strings.Contains(string(exported), `"dirty.txt (modified externally)"`) || !strings.Contains(string(exported), `"created.txt"`) {
		t.Fatalf("exported JSON missing undo fields: err=%v body=%s", err, exported)
	}

	// 即使报告中存在含 ANSI/控制/换行字符的脏数据，writeInspection 也必须彻底净化。
	var cleanBuf bytes.Buffer
	dirty := sessions.AuditReport{
		Version:   1,
		SessionID: "sess-dirty",
		Undos: []sessions.UndoAuditEvent{{
			AuditPosition: sessions.AuditPosition{SessionID: "sess-dirty", UserTurn: 1},
			TargetTurn:    1,
			Outcome:       "ok\x1b[31m\nfake",
			Restored:      []string{"a\x1b]52;c;ZGF0YQ==\x07.txt"},
			Conflicts:     []string{"b\n\r.txt (modified)"},
			FinishedAt:    ts,
		}},
	}
	if err := writeInspection(&cleanBuf, dirty); err != nil {
		t.Fatalf("writeInspection(dirty): %v", err)
	}
	if strings.ContainsAny(cleanBuf.String(), "\x1b\x07\r") || strings.Contains(cleanBuf.String(), "outcome=ok\nfake") {
		t.Fatalf("writeInspection leaked control/escape characters:\n%q", cleanBuf.String())
	}
}

func TestInspectSubagentAuditTextJSONAndExport(t *testing.T) {
	ts := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	home := t.TempDir()
	base := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MINI_AGENT_DIR", base)

	in1, out1 := 120, 30
	in2, out2 := 80, 20
	rec := sessions.New(sessions.Dir())
	rec.OpenAudited(sessions.Meta{Cwd: base, StartedAt: ts, Model: "main-m"})
	id := strings.TrimSuffix(filepath.Base(rec.Path()), ".jsonl")
	rec.RequestAudit(sessions.RequestAuditEvent{
		AuditPosition:      sessions.AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 1},
		CallKind:           sessions.UsageMain,
		Model:              "main-m",
		RedactedEndpoint:   "https://api.example.test",
		InstructionSources: []string{"AGENTS.md"},
		CaptureMode:        sessions.CaptureSummary,
	})
	rec.RequestAudit(sessions.RequestAuditEvent{
		AuditPosition:      sessions.AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 2},
		CallKind:           sessions.UsageSubagent,
		SubagentCallID:     "call_sub_1",
		Model:              "sub-m",
		RedactedEndpoint:   "https://sub.example.test",
		InstructionSources: []string{"subagent"},
		CaptureMode:        sessions.CaptureSummary,
	})
	rec.UsageAudit(sessions.UsageAuditEvent{
		AuditPosition:  sessions.AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 2},
		CallKind:       sessions.UsageSubagent,
		SubagentCallID: "call_sub_1",
		Model:          "sub-m",
		Input:          &in1,
		Output:         &out1,
		Cost:           sessions.UsageCost{Status: sessions.CostUnknown},
		Outcome:        sessions.UsageOK,
	})
	rec.UsageAudit(sessions.UsageAuditEvent{
		AuditPosition:  sessions.AuditPosition{SessionID: id, UserTurn: 1, ModelTurn: 1, Attempt: 3},
		CallKind:       sessions.UsageSubagent,
		SubagentCallID: "call_sub_1",
		Model:          "sub-m",
		Input:          &in2,
		Output:         &out2,
		Cost:           sessions.UsageCost{Status: sessions.CostUnknown},
		Outcome:        sessions.UsageOK,
	})
	rec.Close()

	var human bytes.Buffer
	cmd := newInspectCommand()
	cmd.SetOut(&human)
	cmd.SetArgs([]string{id})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("inspect %s: %v", id, err)
	}
	out := human.String()
	for _, want := range []string{
		`kind=main`,
		`kind=subagent subagent="call_sub_1"`,
		`subagent total (2 calls) · input=200 output=50`,
		`1/1/2 subagent subagent="call_sub_1" ok · input=120 output=30`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("inspect text missing %q:\n%s", want, out)
		}
	}

	var jsonOut bytes.Buffer
	exportPath := filepath.Join(home, "subagent-export.json")
	jcmd := newInspectCommand()
	jcmd.SetOut(&jsonOut)
	jcmd.SetArgs([]string{id, "--json", "--export", exportPath})
	if err := jcmd.Execute(); err != nil {
		t.Fatalf("inspect --json --export: %v", err)
	}
	var parsed sessions.AuditReport
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal json: %v", err)
	}
	if len(parsed.Requests) != 2 || parsed.Requests[1].CallKind != sessions.UsageSubagent || parsed.Requests[1].SubagentCallID != "call_sub_1" {
		t.Fatalf("json requests mismatch: %+v", parsed.Requests)
	}
	exported, err := os.ReadFile(exportPath)
	if err != nil || !strings.Contains(string(exported), `"call_kind": "subagent"`) || !strings.Contains(string(exported), `"subagent_call_id": "call_sub_1"`) {
		t.Fatalf("exported JSON missing subagent fields: err=%v body=%s", err, exported)
	}

	// 恶意控制字符在文本展示边界必须被 SanitizeInline 净化。
	var dirtyBuf bytes.Buffer
	dirty := sessions.AuditReport{
		Version:   1,
		SessionID: "sess-sub-dirty",
		Requests: []sessions.RequestAuditEvent{{
			AuditPosition:  sessions.AuditPosition{SessionID: "sess-sub-dirty", UserTurn: 1, ModelTurn: 1, Attempt: 1},
			CallKind:       "subagent\x1b[31m\nfake",
			SubagentCallID: "call\x1b]52;c;ZGF0YQ==\x07\nid",
			Model:          "m",
			CaptureMode:    sessions.CaptureSummary,
		}},
		Usage: []sessions.UsageAuditEvent{{
			AuditPosition:  sessions.AuditPosition{SessionID: "sess-sub-dirty", UserTurn: 1, ModelTurn: 1, Attempt: 1},
			CallKind:       sessions.UsageSubagent,
			SubagentCallID: "call\x1b[31m\nid",
			Outcome:        sessions.UsageOK,
			Cost:           sessions.UsageCost{Status: sessions.CostUnknown},
		}},
	}
	if err := writeInspection(&dirtyBuf, dirty); err != nil {
		t.Fatalf("writeInspection(dirty): %v", err)
	}
	if strings.ContainsAny(dirtyBuf.String(), "\x1b\x07\r") || strings.Contains(dirtyBuf.String(), "kind=subagent\nfake") {
		t.Fatalf("writeInspection leaked control chars:\n%q", dirtyBuf.String())
	}
}
