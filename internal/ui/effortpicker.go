package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
)

const effortPickerMaxRows = 3

// effortPickerState 管理输入框上方的横轴 /effort 滑块状态（←/→ 边界钳位、Enter 确认、Esc 取消）。
type effortPickerState struct {
	active   bool
	selected int
}

func (p *effortPickerState) open(current string) {
	p.active = true
	p.selected = effortIndex(normalizeEffortOrDefault(current))
}

func (p *effortPickerState) close() {
	p.active = false
}

// move 沿横轴左右移动一档并在 [off, max] 两端钳位，符合滑块直觉（不误回绕）。
func (p *effortPickerState) move(delta int) {
	if len(validEffortLevels) == 0 {
		p.selected = 0
		return
	}
	next := p.selected + delta
	if next < 0 {
		next = 0
	}
	if maxIdx := len(validEffortLevels) - 1; next > maxIdx {
		next = maxIdx
	}
	p.selected = next
}

func (p *effortPickerState) setIndex(idx int) {
	if len(validEffortLevels) == 0 {
		p.selected = 0
		return
	}
	if idx < 0 {
		idx = 0
	}
	if maxIdx := len(validEffortLevels) - 1; idx > maxIdx {
		idx = maxIdx
	}
	p.selected = idx
}

func (p *effortPickerState) selectedLevel() string {
	if p.selected < 0 || p.selected >= len(validEffortLevels) {
		return "off"
	}
	return validEffortLevels[p.selected]
}

func effortIndex(level string) int {
	for i, v := range validEffortLevels {
		if v == level {
			return i
		}
	}
	return 0
}

func effortDescription(level string, msg i18n.Messages) string {
	switch level {
	case "low":
		return msg.EffortDescLow
	case "medium":
		return msg.EffortDescMedium
	case "high":
		return msg.EffortDescHigh
	case "xhigh":
		return msg.EffortDescXHigh
	case "max":
		return msg.EffortDescMax
	default:
		return msg.EffortDescOff
	}
}

func (p *effortPickerState) render(current string, width, maxRows int, pal Palette, msg i18n.Messages) string {
	if !p.active || maxRows <= 0 {
		return ""
	}
	w := max(4, width)
	curNorm := normalizeEffortOrDefault(current)
	lvl := p.selectedLevel()
	desc := effortDescription(lvl, msg)
	if lvl == curNorm {
		desc += " " + msg.EffortCurrentTag
	}

	var header, track string
	if w >= 64 {
		header = pal.Muted.Render(FitWidth("▸ "+msg.PickerTitleEffort+" · "+msg.KeyHintEffortSlider, w))
		track = p.renderWideTrack(w, pal)
		if ansi.StringWidth(track) > w {
			track = p.renderCompactTrack(w, pal)
		}
	} else {
		header = pal.Muted.Render(FitWidth("▸ "+msg.PickerTitleEffort+" · "+msg.KeyHintEffortSliderCompact, w))
		track = p.renderCompactTrack(w, pal)
	}

	if maxRows == 1 {
		return track
	}
	if maxRows == 2 {
		return header + "\n" + track
	}
	descLine := pal.Muted.Render(FitWidth("  "+desc, w))
	return header + "\n" + track + "\n" + descLine
}

func (p *effortPickerState) renderWideTrack(width int, pal Palette) string {
	var b strings.Builder
	b.WriteString("  ")
	for i, name := range validEffortLevels {
		if i > 0 {
			if i <= p.selected {
				b.WriteString(pal.EffortTrackActive.Render(" ━━ "))
			} else {
				b.WriteString(pal.EffortTrackMuted.Render(" ── "))
			}
		}
		dot := "○"
		if p.selected > 0 && i <= p.selected {
			dot = "●"
		}
		label := dot + " " + name
		switch {
		case i == p.selected:
			b.WriteString(pal.Select.Padding(0, 0).Render("[" + label + "]"))
		case i < p.selected:
			b.WriteString(pal.EffortTrackActive.Render(label))
		default:
			b.WriteString(pal.Muted.Render(label))
		}
	}
	out := b.String()
	if ansi.StringWidth(out) > width {
		return FitWidth(out, width)
	}
	return out
}

func (p *effortPickerState) renderCompactTrack(width int, pal Palette) string {
	lvl := p.selectedLevel()
	dot := "○"
	if p.selected > 0 {
		dot = "●"
	}
	leftArrow := pal.EffortTrackActive.Render("‹")
	if p.selected <= 0 {
		leftArrow = pal.EffortTrackMuted.Render("‹")
	}
	rightArrow := pal.EffortTrackActive.Render("›")
	if p.selected >= len(validEffortLevels)-1 {
		rightArrow = pal.EffortTrackMuted.Render("›")
	}
	pill := pal.Select.Padding(0, 0).Render("[" + dot + " " + lvl + "]")

	dots := make([]string, len(validEffortLevels))
	for i := range validEffortLevels {
		if p.selected > 0 && i <= p.selected {
			dots[i] = pal.EffortTrackActive.Render("●")
		} else {
			dots[i] = pal.EffortTrackMuted.Render("○")
		}
	}
	out := "  " + leftArrow + " " + pill + " " + rightArrow + "  " + strings.Join(dots, " ")
	if ansi.StringWidth(out) > width {
		return FitWidth("  "+leftArrow+" "+pill+" "+rightArrow, width)
	}
	return out
}

func (m *Model) openEffortPicker() tea.Cmd {
	m.optionPicker.close()
	m.atPicker.cancelLoad()
	m.atPicker.close()
	m.slashPicker.reset()
	m.slashPicker.dismiss()
	m.effortPicker.open(m.currentEffort())
	return nil
}

func (m *Model) effortPickerVisible() bool {
	if m.focus != focusInput || m.quitting {
		return false
	}
	return m.effortPicker.active && m.pickerPageBudget(effortPickerMaxRows) > 0
}

func (m *Model) handleEffortPickerKey(k tea.Key) (tea.Cmd, bool) {
	if !m.effortPicker.active {
		return nil, false
	}
	switch {
	case k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "":
		m.effortPicker.close()
		return nil, true

	case (k.Code == tea.KeyLeft && k.Mod == 0 && k.Text == "") ||
		(k.Code == tea.KeyTab && k.Mod == tea.ModShift && k.Text == "") ||
		(k.Mod == 0 && (k.Code == 'h' || k.Text == "h")):
		m.effortPicker.move(-1)
		return nil, true

	case (k.Code == tea.KeyRight && k.Mod == 0 && k.Text == "") ||
		(k.Code == tea.KeyTab && k.Mod == 0 && k.Text == "") ||
		(k.Mod == 0 && (k.Code == 'l' || k.Text == "l")):
		m.effortPicker.move(1)
		return nil, true

	case k.Code == tea.KeyHome && k.Mod == 0 && k.Text == "":
		m.effortPicker.setIndex(0)
		return nil, true

	case k.Code == tea.KeyEnd && k.Mod == 0 && k.Text == "":
		m.effortPicker.setIndex(len(validEffortLevels) - 1)
		return nil, true

	case isPlainEnter(k):
		lvl := m.effortPicker.selectedLevel()
		m.effortPicker.close()
		return m.runEffortSwitch(lvl), true
	}
	return nil, true
}
