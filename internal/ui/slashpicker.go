package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
)

const (
	maxSlashPickerRows = 6
	slashColPadSpaces  = 4
)

type slashCommandSpec struct {
	name      string
	takesArg  bool
	hasPicker bool
	isAlias   bool
	desc      func(i18n.Messages) string
}

var slashCatalog = []slashCommandSpec{
	{name: "/help", desc: func(m i18n.Messages) string { return m.SlashDescHelp }},
	{name: "/new", desc: func(m i18n.Messages) string { return m.SlashDescNew }},
	{name: "/clear", isAlias: true, desc: func(m i18n.Messages) string { return m.SlashDescNew }},
	{name: "/resume", takesArg: true, hasPicker: true, desc: func(m i18n.Messages) string { return m.SlashDescResume }},
	{name: "/model", takesArg: true, hasPicker: true, desc: func(m i18n.Messages) string { return m.SlashDescModel }},
	{name: "/effort", takesArg: true, hasPicker: true, desc: func(m i18n.Messages) string { return m.SlashDescEffort }},
	{name: "/compact", desc: func(m i18n.Messages) string { return m.SlashDescCompact }},
	{name: "/mode", takesArg: true, hasPicker: true, desc: func(m i18n.Messages) string { return m.SlashDescMode }},
	{name: "/mcp", desc: func(m i18n.Messages) string { return m.SlashDescMCP }},
	{name: "/lang", takesArg: true, hasPicker: true, desc: func(m i18n.Messages) string { return m.SlashDescLang }},
	{name: "/language", takesArg: true, hasPicker: true, isAlias: true, desc: func(m i18n.Messages) string { return m.SlashDescLang }},
	{name: "/thinking", takesArg: true, hasPicker: true, desc: func(m i18n.Messages) string { return m.SlashDescThinking }},
	{name: "/inspect", takesArg: true, desc: func(m i18n.Messages) string { return m.SlashDescInspect }},
	{name: "/attach", takesArg: true, desc: func(m i18n.Messages) string { return m.SlashDescAttach }},
	{name: "/paste", desc: func(m i18n.Messages) string { return m.SlashDescPaste }},
	{name: "/exit", desc: func(m i18n.Messages) string { return m.SlashDescExit }},
	{name: "/quit", isAlias: true, desc: func(m i18n.Messages) string { return m.SlashDescExit }},
}

func slashCommandColWidth() int {
	maxW := 0
	for _, c := range slashCatalog {
		if w := ansi.StringWidth(c.name); w > maxW {
			maxW = w
		}
	}
	return maxW + slashColPadSpaces
}

func normalizeSlashPrefix(raw string) (string, bool) {
	p := strings.ToLower(strings.TrimLeft(raw, " \t"))
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t\n\r") {
		return "", false
	}
	return p, true
}

func matchingSlashItems(raw string) []slashCommandSpec {
	p, ok := normalizeSlashPrefix(raw)
	if !ok {
		return nil
	}
	var out []slashCommandSpec
	for _, c := range slashCatalog {
		if p == "/" {
			if !c.isAlias {
				out = append(out, c)
			}
			continue
		}
		if strings.HasPrefix(c.name, p) {
			out = append(out, c)
		}
	}
	return out
}

func matchingSlashCommands(prefix string) []string {
	items := matchingSlashItems(prefix)
	if len(items) == 0 {
		return nil
	}
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.name
	}
	return out
}

// slashPickerState 管理垂直对齐斜杠命令菜单的游标、视口滚动窗口与单焦点显隐。
type slashPickerState struct {
	selected  int
	offset    int
	lastQuery string
	dismissed bool
}

func (p *slashPickerState) reset() {
	p.selected = 0
	p.offset = 0
	p.lastQuery = ""
	p.dismissed = false
}

func (p *slashPickerState) dismiss() {
	p.dismissed = true
}

func (p *slashPickerState) syncQuery(raw string) {
	q, _ := normalizeSlashPrefix(raw)
	if q != p.lastQuery {
		p.lastQuery = q
		p.selected = 0
		p.offset = 0
	}
}

func (p *slashPickerState) onInputEdited(raw string) {
	p.dismissed = false
	p.syncQuery(raw)
}

func (p *slashPickerState) visibleRows(maxRows int) int {
	if maxRows <= 0 {
		return 0
	}
	return min(maxSlashPickerRows, maxRows)
}

func (p *slashPickerState) clampSelection(total, maxRows int) {
	if total <= 0 {
		p.selected, p.offset = 0, 0
		return
	}
	p.selected = min(max(0, p.selected), total-1)
	win := p.visibleRows(maxRows)
	if win <= 0 {
		p.offset = 0
		return
	}
	if p.selected < p.offset {
		p.offset = p.selected
	} else if p.selected >= p.offset+win {
		p.offset = p.selected - win + 1
	}
	if maxOff := max(0, total-win); p.offset > maxOff {
		p.offset = maxOff
	}
	p.offset = max(0, p.offset)
}

func (p *slashPickerState) move(delta int, raw string, maxRows int) {
	p.syncQuery(raw)
	matches := matchingSlashItems(raw)
	if n := len(matches); n > 0 {
		p.selected = (p.selected + delta%n + n) % n
		p.clampSelection(n, maxRows)
	}
}

func (p *slashPickerState) selectedItem(raw string) (slashCommandSpec, bool) {
	p.syncQuery(raw)
	matches := matchingSlashItems(raw)
	if len(matches) == 0 {
		return slashCommandSpec{}, false
	}
	p.selected = min(max(0, p.selected), len(matches)-1)
	return matches[p.selected], true
}

func (p *slashPickerState) render(raw string, width, maxRows int, pal Palette, msg i18n.Messages) string {
	p.syncQuery(raw)
	matches := matchingSlashItems(raw)
	win := p.visibleRows(maxRows)
	if len(matches) == 0 || win <= 0 {
		return ""
	}
	p.clampSelection(len(matches), win)
	visible := min(len(matches)-p.offset, win)
	if visible <= 0 {
		return ""
	}

	colW := slashCommandColWidth()
	rows := make([]string, 0, visible)
	for i := 0; i < visible; i++ {
		idx := p.offset + i
		item := matches[idx]
		desc := SanitizeInline(item.desc(msg))
		pad := max(1, colW-ansi.StringWidth(item.name))
		cmdCell := item.name + strings.Repeat(" ", pad)

		prefix := "  "
		if idx == p.selected {
			prefix = "▸ "
		}
		const prefixW = 2
		cmdW := ansi.StringWidth(cmdCell)
		if prefixW+cmdW >= width {
			plain := FitWidth(prefix+cmdCell+desc, max(4, width))
			if idx == p.selected {
				rows = append(rows, pal.Select.Padding(0, 0).Render(plain))
			} else {
				rows = append(rows, pal.Muted.Render(plain))
			}
			continue
		}

		fittedDesc := FitWidth(desc, width-prefixW-cmdW)
		if idx == p.selected {
			// 选中行剥离默认左右内边距，确保命令列与说明列与未选中行严格同列对齐。
			rows = append(rows, pal.Select.Padding(0, 0).Render(prefix+cmdCell+fittedDesc))
		} else {
			rows = append(rows, prefix+pal.Heading.Render(cmdCell)+pal.Muted.Render(fittedDesc))
		}
	}
	return strings.Join(rows, "\n")
}

func (m *Model) slashPickerPageBudget() int {
	return m.pickerPageBudget(maxSlashPickerRows)
}

func (m *Model) slashSuggestionsVisible() bool {
	if m.focus != focusInput || m.running || m.hookBusy || m.quitting || m.optionPicker.active || m.optionPicker.loading || m.slashPicker.dismissed {
		return false
	}
	return len(matchingSlashItems(m.input.Value())) > 0 && m.slashPickerPageBudget() > 0
}

func (m *Model) handleSlashPickerKey(k tea.Key) (tea.Cmd, bool) {
	if !m.slashSuggestionsVisible() {
		return nil, false
	}
	switch {
	case k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "":
		m.slashPicker.dismiss()
		return nil, true

	case (k.Code == tea.KeyUp && k.Mod == 0 && k.Text == "") || (k.Code == 'p' && k.Mod == tea.ModCtrl && k.Text == ""):
		m.slashPicker.move(-1, m.input.Value(), m.slashPickerPageBudget())
		return nil, true

	case (k.Code == tea.KeyDown && k.Mod == 0 && k.Text == "") || (k.Code == 'n' && k.Mod == tea.ModCtrl && k.Text == ""):
		m.slashPicker.move(1, m.input.Value(), m.slashPickerPageBudget())
		return nil, true

	case k.Code == tea.KeyTab && k.Mod == 0 && k.Text == "":
		item, ok := m.slashPicker.selectedItem(m.input.Value())
		if !ok {
			return nil, false
		}
		fill := item.name
		if item.takesArg {
			fill += " "
		}
		m.input.SetValue(fill)
		m.input.MoveToEnd()
		m.slashPicker.reset()
		m.slashPicker.dismiss()
		return nil, true

	case isPlainEnter(k):
		item, ok := m.slashPicker.selectedItem(m.input.Value())
		if !ok {
			return nil, false
		}
		trimmed := strings.TrimSpace(m.input.Value())
		if !item.takesArg || item.hasPicker || strings.EqualFold(trimmed, item.name) {
			if !m.canSubmitWhileBusy(item.name) {
				return m.printLine(m.pal.Warn, "▸ "+m.msg.SlashBusyBlocked), true
			}
			m.input.Reset()
			m.slashPicker.reset()
			m.atPicker.cancelLoad()
			m.atPicker.close()
			return m.submitText(item.name), true
		}
		m.input.SetValue(item.name + " ")
		m.input.MoveToEnd()
		m.slashPicker.reset()
		m.slashPicker.dismiss()
		return nil, true
	}
	return nil, false
}

// formatSlashHelp 按可用终端宽度格式化 /help 两列对齐输出，确保折行后的说明续行仍严格对齐在命令列右侧。
func formatSlashHelp(width int, msg i18n.Messages) string {
	cmdColW := slashCommandColWidth()
	colWidth := 2 + cmdColW
	lines := make([]string, 0, len(slashCatalog)+1)
	header := SanitizeInline(msg.SlashCommandsHeader)
	if width > 0 {
		header = FitWidth(header, max(4, width))
	}
	lines = append(lines, header)

	for _, c := range slashCatalog {
		if c.isAlias {
			continue
		}
		pad := max(1, cmdColW-ansi.StringWidth(c.name))
		prefix := "  " + c.name + strings.Repeat(" ", pad)
		desc := SanitizeInline(c.desc(msg))
		if width <= 0 {
			lines = append(lines, prefix+desc)
			continue
		}
		if width >= colWidth+10 {
			descW := width - colWidth
			wrapped := WrapLines(desc, descW)
			if len(wrapped) == 0 {
				lines = append(lines, strings.TrimRight(prefix, " "))
				continue
			}
			indent := strings.Repeat(" ", colWidth)
			for i, part := range wrapped {
				if i == 0 {
					lines = append(lines, prefix+part)
				} else {
					lines = append(lines, indent+part)
				}
			}
			continue
		}
		lines = append(lines, FitWidth("  "+c.name, max(4, width)))
		subW := max(4, width-4)
		for _, part := range WrapLines(desc, subW) {
			lines = append(lines, FitWidth("    "+part, max(4, width)))
		}
	}
	return strings.Join(lines, "\n")
}
