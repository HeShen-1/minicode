package ui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
)

func TestSlashPickerPrimaryListAndStrictColumnAlignment(t *testing.T) {
	primary := []string{"/help", "/new", "/resume", "/model", "/effort", "/compact", "/mode", "/mcp", "/lang", "/thinking", "/inspect", "/attach", "/paste", "/exit"}
	if got := matchingSlashCommands("/"); strings.Join(got, ",") != strings.Join(primary, ",") {
		t.Fatalf("matchingSlashCommands(\"/\") = %v, want %v (no duplicate aliases)", got, primary)
	}

	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		m := newInteractTestModel(nil, HostHooks{}, nil)
		m.setLang(lang)
		m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
		m.input.SetValue("/")
		m.input.MoveToEnd()

		if !m.slashSuggestionsVisible() {
			t.Fatalf("lang=%s expected slash picker visible on '/'", lang)
		}

		// 验证所有主命令的说明列均从完全一致的左对齐列开始，且命令与说明之间至少保留 4 个空格。
		msg := i18n.For(lang)
		descs := []string{
			msg.SlashDescHelp, msg.SlashDescNew, msg.SlashDescResume, msg.SlashDescModel, msg.SlashDescEffort, msg.SlashDescCompact,
			msg.SlashDescMode, msg.SlashDescMCP, msg.SlashDescLang, msg.SlashDescThinking, msg.SlashDescInspect,
			msg.SlashDescAttach, msg.SlashDescPaste, msg.SlashDescExit,
		}
		rendered := ansi.Strip(m.slashPicker.render("/", 90, 12, m.pal, msg))
		rows := strings.Split(rendered, "\n")
		if len(rows) != maxSlashPickerRows {
			t.Fatalf("lang=%s initial '/' menu rows = %d, want %d (capped at maxSlashPickerRows)", lang, len(rows), maxSlashPickerRows)
		}

		wantDescCol := -1
		for step := 0; step < len(primary); step++ {
			viewPlain := ansi.Strip(m.View().Content)
			if !strings.Contains(viewPlain, "▸ "+primary[step]) {
				t.Fatalf("lang=%s step %d: selected %q not marked with ▸ in View:\n%s", lang, step, primary[step], viewPlain)
			}
			for _, line := range strings.Split(viewPlain, "\n") {
				rest := line
				switch {
				case strings.HasPrefix(line, "▸ /"):
					rest = strings.TrimPrefix(line, "▸ ")
				case strings.HasPrefix(line, "  /"):
					rest = strings.TrimPrefix(line, "  ")
				default:
					continue
				}
				idx := -1
				for i, cmd := range primary {
					if strings.HasPrefix(rest, cmd+" ") {
						idx = i
						break
					}
				}
				if idx < 0 {
					t.Fatalf("lang=%s unexpected slash menu row: %q", lang, line)
				}
				byteCol := strings.Index(line, descs[idx])
				if byteCol < 0 {
					t.Fatalf("lang=%s row %q missing description %q", lang, line, descs[idx])
				}
				visCol := ansi.StringWidth(line[:byteCol])
				if wantDescCol < 0 {
					wantDescCol = visCol
				} else if visCol != wantDescCol {
					t.Fatalf("lang=%s row %q description starts at visual col %d, want %d", lang, line, visCol, wantDescCol)
				}
				minGapEnd := 2 + len(primary[idx]) + slashColPadSpaces
				if visCol < minGapEnd {
					t.Fatalf("lang=%s row %q gap too small: descCol=%d < min=%d", lang, line, visCol, minGapEnd)
				}
			}
			m.Update(keyPress(tea.KeyDown, 0, ""))
		}

		// /help 输出采用同样的整齐双列对齐格式。
		helpOut := pumpTestCmd(t, m, m.handleSlash("/help"))
		helpLines := strings.Split(strings.TrimSpace(helpOut), "\n")
		if len(helpLines) != 15 {
			t.Fatalf("lang=%s /help lines = %d, want 15:\n%s", lang, len(helpLines), helpOut)
		}
		for i, desc := range descs {
			byteCol := strings.Index(helpLines[i+1], desc)
			if byteCol < 0 {
				t.Fatalf("lang=%s /help row %d missing %q: %q", lang, i+1, desc, helpLines[i+1])
			}
			if visCol := ansi.StringWidth(helpLines[i+1][:byteCol]); visCol != wantDescCol {
				t.Fatalf("lang=%s /help row %d desc starts at visual col %d, want menu col %d: %q", lang, i+1, visCol, wantDescCol, helpLines[i+1])
			}
		}
	}
}

func TestSlashPickerNavigationScrollBudget40x8(t *testing.T) {
	m := newInteractTestModel(nil, HostHooks{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 8})
	m.input.SetValue("/")
	m.input.MoveToEnd()

	primary := matchingSlashCommands("/")
	for step := 0; step < len(primary); step++ {
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) > 8 {
			t.Fatalf("step %d: View height %d exceeds 8:\n%s", step, len(lines), ansi.Strip(v.Content))
		}
		for idx, l := range lines {
			if cw := ansi.StringWidth(l); cw > 40 {
				t.Errorf("step %d line %d width %d > 40: %q", step, idx, cw, ansi.Strip(l))
			}
		}
		plain := ansi.Strip(v.Content)
		if !strings.Contains(plain, "▸ "+primary[step]) {
			t.Fatalf("step %d: selected item %q scrolled off-screen at 40x8:\n%s", step, primary[step], plain)
		}
		m.Update(keyPress(tea.KeyDown, 0, ""))
	}

	// Up 从索引 0 环绕到底部最后一项 /exit，并确保它在 40x8 下可见。
	m.Update(keyPress(tea.KeyUp, 0, ""))
	plain := ansi.Strip(m.View().Content)
	if !strings.Contains(plain, "▸ /exit") {
		t.Fatalf("Up wrap-around did not reveal '▸ /exit' at 40x8:\n%s", plain)
	}

	// Ctrl+N / Ctrl+P 导航等价于 Down / Up。
	m.Update(keyPress('n', tea.ModCtrl, ""))
	if !strings.Contains(ansi.Strip(m.View().Content), "▸ /help") {
		t.Fatalf("Ctrl+N did not wrap back to /help:\n%s", ansi.Strip(m.View().Content))
	}
	m.Update(keyPress('p', tea.ModCtrl, ""))
	if !strings.Contains(ansi.Strip(m.View().Content), "▸ /exit") {
		t.Fatalf("Ctrl+P did not move back to /exit:\n%s", ansi.Strip(m.View().Content))
	}
}

func TestSlashPickerTabEnterExecutionAndAliases(t *testing.T) {
	var calls []string
	hooks := HostHooks{
		OnNew: func(context.Context) (string, error) {
			calls = append(calls, "new")
			return "reset ok", nil
		},
		OnModel: func(_ context.Context, name string) (string, string, error) {
			calls = append(calls, "model:"+name)
			if name == "" {
				return "", "current model: test-model", nil
			}
			return name, "", nil
		},
		OnCompact: func(context.Context) (string, error) {
			calls = append(calls, "compact")
			return "compacted", nil
		},
		OnResume: func(_ context.Context, target string) (string, error) {
			calls = append(calls, "resume:"+target)
			return "resumed", nil
		},
	}
	m := newInteractTestModel(nil, hooks, nil)

	// 1) Tab 对带参命令补全后追加空格并关闭菜单；对无参命令直接补全并关闭菜单。
	m.input.SetValue("/mo")
	m.input.MoveToEnd()
	m.Update(keyPress(tea.KeyTab, 0, ""))
	if m.input.Value() != "/model " || m.slashSuggestionsVisible() {
		t.Fatalf("Tab on /mo = (%q, visible=%v), want ('/model ', false)", m.input.Value(), m.slashSuggestionsVisible())
	}

	m.input.SetValue("/he")
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited(m.input.Value())
	m.Update(keyPress(tea.KeyTab, 0, ""))
	if m.input.Value() != "/help" || m.slashSuggestionsVisible() {
		t.Fatalf("Tab on /he = (%q, visible=%v), want ('/help', false)", m.input.Value(), m.slashSuggestionsVisible())
	}

	// 2) 非交互选择器的带参命令（如 /inspect）部分前缀按 Enter 补全空格；
	// 支持交互选择器的命令（如 /model）按 Enter 直接提交无参命令（唤起选择器或查询钩子），按 Tab 才补全空格手输参数。
	m.input.SetValue("/ins")
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited(m.input.Value())
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if m.input.Value() != "/inspect " || len(calls) != 0 {
		t.Fatalf("Enter on partial /ins = (%q, calls=%v), want ('/inspect ', nil)", m.input.Value(), calls)
	}

	m.input.SetValue("/mo")
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited(m.input.Value())
	pumpTestCmd(t, m, m.UpdateAndRunEnterForTest(t))
	if m.input.Value() != "" || len(calls) != 1 || calls[0] != "model:" {
		t.Fatalf("Enter on partial picker command /mo = (input=%q, calls=%v), want ('', [model:])", m.input.Value(), calls)
	}

	// 3) 无参命令在部分前缀下按 Enter 立即执行（如 /comp -> /compact）；
	// 从 '/' 向下选中带交互选择器的 /effort 按 Enter 直接打开思考强度选择器。
	m.input.SetValue("/comp")
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited(m.input.Value())
	pumpTestCmd(t, m, m.UpdateAndRunEnterForTest(t))
	if m.input.Value() != "" || len(calls) != 2 || calls[1] != "compact" {
		t.Fatalf("Enter on partial /comp = (input=%q, calls=%v), want ('', [model: compact])", m.input.Value(), calls)
	}

	m.input.SetValue("/")
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited(m.input.Value())
	m.Update(keyPress(tea.KeyDown, 0, "")) // /new
	m.Update(keyPress(tea.KeyDown, 0, "")) // /resume
	m.Update(keyPress(tea.KeyDown, 0, "")) // /model
	m.Update(keyPress(tea.KeyDown, 0, "")) // /effort
	m.Update(keyPress(tea.KeyEnter, 0, ""))
	if m.input.Value() != "" || !m.optionPickerVisible() || m.optionPicker.kind != pickerEffort {
		t.Fatalf("Enter on /effort from '/' = (input=%q, visible=%v, kind=%v), want ('', true, pickerEffort)", m.input.Value(), m.optionPickerVisible(), m.optionPicker.kind)
	}
	m.Update(keyPress(tea.KeyEsc, 0, ""))

	// 4) 别名匹配：/cl -> /clear，/langu -> /language，/qu -> /quit。
	for _, tc := range []struct {
		prefix string
		want   string
		desc   string
	}{
		{"/cl", "/clear", m.msg.SlashDescNew},
		{"/langu", "/language", m.msg.SlashDescLang},
		{"/qu", "/quit", m.msg.SlashDescExit},
	} {
		m.input.SetValue(tc.prefix)
		m.input.MoveToEnd()
		m.slashPicker.onInputEdited(m.input.Value())
		rendered := ansi.Strip(m.View().Content)
		if !strings.Contains(rendered, "▸ "+tc.want) || !strings.Contains(rendered, tc.desc) {
			t.Fatalf("alias %q menu missing %q / %q:\n%s", tc.prefix, tc.want, tc.desc, rendered)
		}
	}

	// /cl 按 Enter 直接执行 /clear -> OnNew。
	m.input.SetValue("/cl")
	m.input.MoveToEnd()
	m.slashPicker.onInputEdited(m.input.Value())
	pumpTestCmd(t, m, m.UpdateAndRunEnterForTest(t))
	if len(calls) != 3 || calls[2] != "new" {
		t.Fatalf("Enter on alias /cl calls = %v, want [model: compact new]", calls)
	}
}

func TestSlashPickerEscAndApprovalFocusIsolation(t *testing.T) {
	m := newInteractTestModel(nil, HostHooks{}, nil)
	m.retainedDraft = "keep retained draft"
	m.queueOverflowWarn = true
	m.input.SetValue("/mo")
	m.input.MoveToEnd()

	if !m.slashSuggestionsVisible() {
		t.Fatal("expected slash menu visible")
	}
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.slashSuggestionsVisible() {
		t.Fatal("Esc must close slash menu")
	}
	if m.retainedDraft != "keep retained draft" {
		t.Fatalf("Esc closing slash menu must not discard retainedDraft: %q", m.retainedDraft)
	}

	// 审批请求到达时自动关闭斜杠菜单且绝不抢占审批焦点或干扰防连发保护窗。
	m.running = true
	m.turnID = 11
	m.input.SetValue("/mo")
	m.slashPicker.onInputEdited("/mo")
	m.running = false // 仅模拟审批到达前的菜单打开态
	if !m.slashSuggestionsVisible() {
		t.Fatal("expected slash menu open before approval")
	}
	m.running = true
	replyCh := make(chan permission.AskResponse, 1)
	m.handleStreamItem(streamItem{
		turnID: 11,
		prompt: &promptEnvelope{
			req: permission.PromptRequest{
				SessionID: "sess-interact",
				CallID:    "call-ap",
				Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"},
			},
			reply: replyCh,
		},
	})
	if m.focus != focusApproval || !m.slashPicker.dismissed {
		t.Fatalf("approval must take exclusive focus and dismiss slash menu: focus=%v dismissed=%v", m.focus, m.slashPicker.dismissed)
	}
	m.running = false
	if m.slashSuggestionsVisible() {
		t.Fatal("slash menu must remain hidden while approval owns focus")
	}
	if strings.Contains(ansi.Strip(m.View().Content), "/model") {
		t.Fatalf("View must not render slash menu during active approval:\n%s", ansi.Strip(m.View().Content))
	}
	m.Update(keyPress(tea.KeyTab, 0, ""))
	if m.approval == nil || m.approval.Selected != 1 {
		t.Fatalf("Tab during approval must control approval bar, got %+v", m.approval)
	}
}

func TestSlashHelpNarrow40ColHangingIndentAlignment(t *testing.T) {
	wantColWidth := 2 + slashCommandColWidth()
	wantIndent := strings.Repeat(" ", wantColWidth)

	for _, lang := range []i18n.Lang{i18n.LangEN, i18n.LangZH} {
		m := newInteractTestModel(nil, HostHooks{}, nil)
		m.setLang(lang)
		m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})

		out := pumpTestCmd(t, m, m.handleSlash("/help"))
		// pumpTestCmd 对单个 tea.Println 消息输出 "{line1\nline2...}"，剥离外围大括号后逐行检查。
		trimmed := strings.TrimSpace(out)
		trimmed = strings.TrimPrefix(trimmed, "{")
		trimmed = strings.TrimSuffix(trimmed, "}")
		lines := strings.Split(trimmed, "\n")
		if len(lines) <= 15 {
			t.Fatalf("lang=%s expected wrapped /help at width=40 (>15 lines), got %d:\n%s", lang, len(lines), trimmed)
		}

		wrappedContinuations := 0
		for idx, line := range lines {
			if cw := ansi.StringWidth(line); cw > 40 {
				t.Errorf("lang=%s /help line %d width %d > 40: %q", lang, idx, cw, line)
			}
			if idx == 0 {
				continue
			}
			// 命令首行以 "  /" 开头且说明列在 wantColWidth；折行续行必须以 wantColWidth 个空格开头。
			if strings.HasPrefix(line, "  /") {
				if ansi.StringWidth(line) < wantColWidth {
					t.Fatalf("lang=%s /help cmd line %d too short: %q", lang, idx, line)
				}
				continue
			}
			if !strings.HasPrefix(line, wantIndent) {
				t.Fatalf("lang=%s /help wrapped continuation line %d fell back to col 1 (want %d-space indent): %q", lang, idx, wantColWidth, line)
			}
			wrappedContinuations++
		}
		if wrappedContinuations == 0 {
			t.Fatalf("lang=%s expected at least one wrapped description continuation at width=40:\n%s", lang, trimmed)
		}

		// 极窄宽度 20 下同样不得超宽。
		m.Update(tea.WindowSizeMsg{Width: 20, Height: 24})
		narrowOut := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(pumpTestCmd(t, m, m.handleSlash("/help"))), "{"), "}")
		for idx, line := range strings.Split(narrowOut, "\n") {
			if cw := ansi.StringWidth(line); cw > 20 {
				t.Errorf("lang=%s narrow width 20 line %d width %d > 20: %q", lang, idx, cw, line)
			}
		}
	}
}
