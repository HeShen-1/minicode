package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
)

func TestEffortSliderNavigationClampingConfirmAndCancel(t *testing.T) {
	var gotEffort string
	hooks := HostHooks{
		OnEffort: func(_ context.Context, level string) (string, string, error) {
			gotEffort = level
			return level, "", nil
		},
	}
	m := newInteractTestModel(nil, hooks, nil)
	m.effort = "medium"
	m.setLang(i18n.LangZH)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})

	// 1) 打开 /effort 时光标自动落在当前档位 medium（索引 2）。
	_ = m.handleSlash("/effort")
	if !m.effortPickerVisible() || m.effortPicker.selectedLevel() != "medium" {
		t.Fatalf("initial effort slider = (visible=%v, level=%q), want (true, medium)", m.effortPickerVisible(), m.effortPicker.selectedLevel())
	}
	wideView := ansi.Strip(m.View().Content)
	for _, want := range []string{"▸ 思考强度", "[● medium]", "━━", "──", "(当前)"} {
		if !strings.Contains(wideView, want) {
			t.Fatalf("wide effort slider missing %q:\n%s", want, wideView)
		}
	}

	// 2) ←/→/h/l/Tab/Shift+Tab/Home/End 移动且两端钳位（不回绕）。
	m.Update(keyPress(tea.KeyLeft, 0, ""))           // low
	m.Update(keyPress('h', 0, "h"))                  // off
	m.Update(keyPress(tea.KeyLeft, 0, ""))           // clamp at off
	m.Update(keyPress(tea.KeyTab, tea.ModShift, "")) // clamp at off
	if got := m.effortPicker.selectedLevel(); got != "off" {
		t.Fatalf("left clamping failed: got %q, want off", got)
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "[○ off]") {
		t.Fatalf("off focus should render [○ off]:\n%s", ansi.Strip(m.View().Content))
	}

	m.Update(keyPress(tea.KeyEnd, 0, ""))   // max
	m.Update(keyPress(tea.KeyRight, 0, "")) // clamp at max
	m.Update(keyPress('l', 0, "l"))         // clamp at max
	if got := m.effortPicker.selectedLevel(); got != "max" {
		t.Fatalf("right clamping failed: got %q, want max", got)
	}

	m.Update(keyPress(tea.KeyHome, 0, ""))  // off
	m.Update(keyPress(tea.KeyTab, 0, ""))   // low
	m.Update(keyPress('l', 0, "l"))         // medium
	m.Update(keyPress(tea.KeyRight, 0, "")) // high
	if got := m.effortPicker.selectedLevel(); got != "high" {
		t.Fatalf("navigation to high failed: got %q", got)
	}

	// 粘贴内容在滑块激活时被安全吞掉，不得泄漏到输入框。
	m.Update(tea.PasteMsg{Content: "pasted-noise"})
	if m.input.Value() != "" {
		t.Fatalf("paste leaked into input while effort slider open: %q", m.input.Value())
	}

	// 3) Esc 取消不改变当前 effort；Ctrl+C 也仅关闭滑块不退出。
	m.Update(keyPress(tea.KeyEsc, 0, ""))
	if m.effortPickerVisible() || m.currentEffort() != "medium" || gotEffort != "" {
		t.Fatalf("Esc mutated effort: visible=%v effort=%q hook=%q", m.effortPickerVisible(), m.currentEffort(), gotEffort)
	}

	_ = m.handleSlash("/effort")
	m.Update(keyPress(tea.KeyRight, 0, "")) // high
	_, ctrlCCmd := m.Update(keyPress('c', tea.ModCtrl, ""))
	if ctrlCCmd != nil || m.quitting || m.effortPickerVisible() || m.currentEffort() != "medium" {
		t.Fatalf("Ctrl+C should only close effort slider without quitting: cmd=%v quitting=%v visible=%v effort=%q",
			ctrlCCmd != nil, m.quitting, m.effortPickerVisible(), m.currentEffort())
	}

	// 4) 再次打开并滑动到 high 按 Enter 提交并刷新底栏。
	_ = m.handleSlash("/effort")
	m.Update(keyPress(tea.KeyRight, 0, "")) // high
	_, confirmCmd := m.Update(keyPress(tea.KeyEnter, 0, ""))
	pumpTestCmd(t, m, confirmCmd)
	if m.effortPickerVisible() || gotEffort != "high" || m.currentEffort() != "high" {
		t.Fatalf("Enter confirm failed: visible=%v hook=%q effort=%q", m.effortPickerVisible(), gotEffort, m.currentEffort())
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "◆ high") {
		t.Fatalf("bottom bar missing ◆ high after slider confirm:\n%s", ansi.Strip(m.View().Content))
	}
}

func TestEffortSliderNarrow40x8And40x10AndApprovalIsolation(t *testing.T) {
	divider := strings.Repeat("─", 20)
	for _, h := range []int{8, 10} {
		t.Run(fmt.Sprintf("40x%d", h), func(t *testing.T) {
			m := newInteractTestModel(nil, HostHooks{}, nil)
			m.cfg.ProviderName = "anthropic"
			m.cfg.ModelName = "glm-5.4"
			m.cfg.Workspace = WorkspaceMeta{
				DisplayDir: "~/work/Golang/minicode",
				GitBranch:  "main",
				GitDirty:   true,
				Toolchains: []ToolchainBadge{{Name: "go", Version: "1.27.0"}},
			}
			m.Update(tea.WindowSizeMsg{Width: 40, Height: h})
			_ = extractPrintText(m.Init())

			baseLines := strings.Split(ansi.Strip(m.View().Content), "\n")
			baseDiv := findLineIndex(baseLines, divider)
			baseIn := findLinePrefixIndex(baseLines, "› ")

			_ = m.handleSlash("/effort")
			if !m.effortPickerVisible() {
				t.Fatal("effort slider did not open on 40-col screen")
			}

			for step := 0; step < len(validEffortLevels); step++ {
				v := m.View()
				lines := strings.Split(ansi.Strip(v.Content), "\n")
				if len(lines) != len(baseLines) {
					t.Fatalf("step %d View height changed %d -> %d:\n%s", step, len(baseLines), len(lines), ansi.Strip(v.Content))
				}
				if m.viewScrolledAbove != 0 {
					t.Fatalf("step %d caused scroll overflow: %d", step, m.viewScrolledAbove)
				}
				for i, l := range lines {
					if cw := ansi.StringWidth(l); cw > 40 {
						t.Errorf("step %d line %d width %d > 40: %q", step, i, cw, l)
					}
				}
				if div := findLineIndex(lines, divider); div != baseDiv {
					t.Fatalf("step %d divider jumped %d -> %d", step, baseDiv, div)
				}
				if in := findLinePrefixIndex(lines, "› "); in != baseIn {
					t.Fatalf("step %d input jumped %d -> %d", step, baseIn, in)
				}
				plain := ansi.Strip(v.Content)
				if !strings.Contains(plain, validEffortLevels[step]) || !strings.Contains(plain, "‹") || !strings.Contains(plain, "›") {
					t.Fatalf("step %d narrow compact track missing level %q:\n%s", step, validEffortLevels[step], plain)
				}
				m.Update(keyPress(tea.KeyRight, 0, ""))
			}

			// 审批到达强制关闭滑块并独占焦点。
			m.running = true
			m.turnID = 88
			replyCh := make(chan permission.AskResponse, 1)
			m.handleStreamItem(streamItem{
				turnID: 88,
				prompt: &promptEnvelope{
					req: permission.PromptRequest{
						SessionID: "s-88",
						CallID:    "c-88",
						Request:   permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"},
					},
					reply: replyCh,
				},
			})
			if m.focus != focusApproval || m.effortPicker.active || m.effortPickerVisible() {
				t.Fatalf("approval did not close effort slider: focus=%v active=%v", m.focus, m.effortPicker.active)
			}
			if len(strings.Split(m.View().Content, "\n")) > h {
				t.Fatalf("approval View exceeded %d rows", h)
			}
		})
	}
}
