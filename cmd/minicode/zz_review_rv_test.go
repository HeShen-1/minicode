package main

// REVIEWER-ONLY diagnostics (frozen ecc0cfc, temp copy; never committed).
// Each TestRV* prints the final screen and a DEFECT_PRESENT verdict instead of failing.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
)

type rvFixture struct {
	vt  *vtScreen
	buf *syncBuf
	tr  *transcript
	box *inputBox
}

func rvAlt(t *testing.T) *rvFixture {
	t.Helper()
	withTheme(t, theme.Spectrum())
	f := &rvFixture{vt: newVT(80, 24), buf: &syncBuf{}}
	alt := wideBodyLayout(80, 24)
	f.tr = newTranscript(f.buf, alt.regionTop(), alt.bodyBottom())
	f.tr.setAnchored(true)
	f.box = newInputBox(f.buf, func() int { return 80 })
	f.box.alt = &alt
	f.box.trans = f.tr
	f.box.vis = altFooterRows - 2
	f.box.SetStatusText("status-row")
	f.buf.WriteString(alt.setup())
	return f
}

func (f *rvFixture) screen() []string {
	f.vt.feed(f.buf.String())
	f.buf.Reset()
	return f.vt.text()
}

func dump(t *testing.T, label string, rows []string, from int) {
	t.Helper()
	for i := from; i < len(rows); i++ {
		t.Logf("  %2d|%s", i+1, rows[i])
	}
	_ = label
}

func boxIntact(rows []string) (bool, int) {
	// find the box top border ('╭') and require content + bottom right below it
	for i, r := range rows {
		if strings.HasPrefix(r, "╭") && i+2 < len(rows) &&
			strings.HasPrefix(rows[i+1], "│") && strings.HasPrefix(rows[i+2], "╰") {
			return true, i
		}
	}
	return false, -1
}

// RV1: queue row shown (box top border lands on body row 20), agent appends a line.
func TestRV1_QueueRowTopBorderInsideScrollRegion(t *testing.T) {
	f := rvAlt(t)
	for i := 0; i < 30; i++ {
		f.tr.writeLines([]string{fmt.Sprintf("line-%02d", i)})
	}
	f.box.DrawPrompt(theme.Spectrum(), "")
	f.screen()
	f.box.ShowQueue([]string{"排队一"}, 0)
	rows := f.screen()
	ok, top := boxIntact(rows)
	t.Logf("after ShowQueue: boxIntact=%v topRow(1-based)=%d", ok, top+1)
	dump(t, "queued", rows, 17)
	f.tr.writeLines([]string{"agent-output-line"}) // agent keeps producing output
	rows = f.screen()
	ok, top = boxIntact(rows)
	t.Logf("after append: boxIntact=%v topRow=%d", ok, top+1)
	dump(t, "after-append", rows, 17)
	t.Logf("DEFECT_PRESENT=%v", !ok)
}

// RV2: two-row draft while the agent streams; any transcript repaint (streamed paragraph
// gains/loses a row, spinner stop, tool line) runs while the box occupies rows <= 20.
func TestRV2_TwoRowDraftWipedByTranscriptRepaint(t *testing.T) {
	f := rvAlt(t)
	f.tr.writeLines([]string{"❯ first question"})
	f.box.DrawPrompt(theme.Spectrum(), "")
	f.screen()
	f.box.Redraw(strings.Repeat("x", 100), 100)
	rows := f.screen()
	ok, top := boxIntact(rows)
	t.Logf("after 2-row draft: boxIntact=%v topRow=%d", ok, top+1)
	dump(t, "draft", rows, 17)
	f.tr.repaint(79)
	rows = f.screen()
	ok, top = boxIntact(rows)
	t.Logf("after repaint: boxIntact=%v topRow=%d", ok, top+1)
	dump(t, "repaint", rows, 17)
	t.Logf("DEFECT_PRESENT=%v", !ok)
}

// RV3: replScreen.resize() re-enter path while a permission ask is pending.
func rvRepl(t *testing.T, out *syncBuf) (*replScreen, *lineSource) {
	t.Helper()
	withTheme(t, theme.Spectrum())
	scr := newScreenProfile(out, colorprofile.TrueColor)
	src := &lineSource{out: scr.writer(), parser: newInputParser()}
	src.restore = func() {} // IsTTY
	box := newInputBox(scr.writer(), src.Width)
	box.frame = scr
	box.vis = 24
	src.box = box
	rs := newReplScreen(scr, src)
	rs.bx = box
	rs.tool = newToolView(nil, src.Width, t.TempDir())
	rs.header = func() string { return "minicode · demo · dir" }
	return rs, src
}

func TestRV3_ResizeReenterErasesPermissionModalTop(t *testing.T) {
	out := &syncBuf{}
	vt := newVT(80, 24)
	rs, src := rvRepl(t, out)
	src.SetFixedSize(80, 24)
	rs.start()
	src.DrawPromptBox()
	vt.feed(out.String())
	out.Reset()

	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "python3 greet.py"}
	// shrink to line-mode while the ask is pending
	src.SetFixedSize(80, 14)
	rs.resize()
	if src.box.OpenPermission(req, "命令默认逐条确认(default 档)") { // alt is gone: text form, permOpen stays true
		t.Fatal("unexpected modal in line-mode")
	}
	fmt.Fprint(src.outLock(), permPromptText(req, "命令默认逐条确认(default 档)"))
	vt.feed(out.String())
	out.Reset()
	rows := vt.text()
	t.Logf("shrunk: text prompt visible=%v", vt.find("[确认]") >= 0)

	// grow back: replScreen.resize() re-enter path (publish -> drawHeader -> repaint -> ReDrawCurrent)
	src.SetFixedSize(80, 24)
	rs.resize()
	vt.feed(out.String())
	out.Reset()
	rows = vt.text()
	dump(t, "grown", rows, 16)
	title, target := vt.find("需要确认") >= 0, vt.find("python3 greet.py") >= 0
	t.Logf("grown: title visible=%v target(command) visible=%v options visible=%v", title, target, vt.find("允许一次") >= 0)
	t.Logf("DEFECT_PRESENT=%v", !title || !target)
}

// RV3b: alt -> alt resize while the ask is pending (baseline behaviour too).
func TestRV3b_AltToAltResizeDuringAsk(t *testing.T) {
	out := &syncBuf{}
	vt := newVT(80, 24)
	rs, src := rvRepl(t, out)
	src.SetFixedSize(80, 24)
	rs.start()
	src.DrawPromptBox()
	if !src.box.OpenPermission(permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "python3 greet.py"}, "命令默认逐条确认") {
		t.Fatal("modal expected")
	}
	vt.feed(out.String())
	out.Reset()
	t.Logf("before resize: modal visible=%v", vt.find("需要确认") >= 0)
	src.SetFixedSize(90, 26)
	rs.resize()
	vt.feed(out.String())
	out.Reset()
	vis := vt.find("需要确认") >= 0
	t.Logf("after alt->alt resize: modal visible=%v permOpen=%v", vis, src.box.PermissionActive())
	t.Logf("DEFECT_PRESENT=%v", !vis)
}

// RV4: sub-agent ask. The task tool builds its child gate with Deps.Mode (the STARTUP mode)
// and shares the ask closure, whose scope label reads the MAIN gate's current mode.
func TestRV4_SubAgentScopeLabelVsChildGateGrant(t *testing.T) {
	f := rvAlt(t)
	f.box.th = theme.Spectrum()
	f.box.DrawPrompt(theme.Spectrum(), "")
	f.screen()
	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser()}
	src.restore = func() {}
	var gate *permission.Gate
	ask := askDecision(src, make(chan string), lateGateMode(&gate)) // repl.go:53
	gate = permission.NewGate(permission.ModeWork, permission.Rules{}, nil, nil) // user: started default, Shift+Tab -> work

	persisted := false
	// task.go: childGate := NewGate(t.deps.Mode=startup default, rules, t.deps.Ask=ask, persist)
	child := permission.NewGate(permission.ModeDefault, permission.Rules{}, ask, func([]string) error { persisted = true; return nil })
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "python3 greet.py"}
	done := make(chan bool, 1)
	go func() { done <- child.Prompt(req, "命令默认逐条确认(default 档)") }()
	deadline := time.Now().Add(2 * time.Second)
	for !src.permissionPending() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	rows := f.screen()
	dump(t, "modal", rows, 17)
	label := ""
	for _, r := range rows {
		if strings.Contains(r, "总是允许") {
			label = r
		}
	}
	src.finishPermission(true, true) // user presses a
	<-done
	out := f.screen()
	hint := false
	for _, r := range out {
		if strings.Contains(r, "[提示]") {
			hint = true
		}
	}
	t.Logf("modal label row: %q", strings.TrimSpace(label))
	t.Logf("after a: persisted to config=%v  hint shown=%v", persisted, hint)
	t.Logf("DEFECT_PRESENT=%v", strings.Contains(label, "写入配置") && !persisted)
}

// RV4b: reverse direction. Started in work, Shift+Tab x3 back to default, then a sub-agent asks.
// Label reads the MAIN gate (default -> "仅本会话" + hint), grant runs on the CHILD gate (work -> persists).
func TestRV4b_SubAgentReverseLabelVsChildGateGrant(t *testing.T) {
	f := rvAlt(t)
	f.box.th = theme.Spectrum()
	f.box.DrawPrompt(theme.Spectrum(), "")
	f.screen()
	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser()}
	src.restore = func() {}
	var gate *permission.Gate
	ask := askDecision(src, make(chan string), lateGateMode(&gate))
	gate = permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil) // main gate now default

	persisted := false
	child := permission.NewGate(permission.ModeWork, permission.Rules{}, ask, func([]string) error { persisted = true; return nil })
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "python3 greet.py"}
	done := make(chan bool, 1)
	go func() { done <- child.Prompt(req, "段 \"python3 greet.py\" 不在 allow_commands,降级为人工确认") }()
	deadline := time.Now().Add(2 * time.Second)
	for !src.permissionPending() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	rows := f.screen()
	label := ""
	for _, r := range rows {
		if strings.Contains(r, "总是允许") {
			label = r
		}
	}
	src.finishPermission(true, true) // user presses a
	<-done
	hint := false
	for _, r := range f.screen() {
		if strings.Contains(r, "[提示]") {
			hint = true
		}
	}
	t.Logf("modal label row: %q", strings.TrimSpace(label))
	t.Logf("after a: persisted to config=%v  hint shown=%v", persisted, hint)
	t.Logf("DEFECT_PRESENT=%v", strings.Contains(label, "仅本会话") && persisted)
}
