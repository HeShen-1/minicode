package ui

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
)

const (
	maxOptionPickerRows        = 6
	optionListTimeout          = 5 * time.Second
	OptionActionSwitchProvider = "switch_provider"
)

// OptionItem 描述行内交互选择器的单个候选项，供 /model、/provider、/mode、/resume、/thinking 复用。
type OptionItem struct {
	Value       string // 选中后传回给命令或回调的值（如 "glm-5.4"、"anthropic"、"work"、sessionID）
	Label       string // 主显示列
	Description string // 右侧次要说明
	Active      bool   // 是否为当前生效项（显示 ● 标记并默认预选中）
	Disabled    bool   // 仅作视觉弱化提示（如缺失环境变量），仍允许选中由宿主返回明确指引
	Action      string // 可选动作标记（如 OptionActionSwitchProvider，用于 /model 末尾跳转 /provider）
}

type optionPickerKind int

const (
	pickerNone optionPickerKind = iota
	pickerModel
	pickerProvider
	pickerMode
	pickerResume
	pickerThinking
	pickerInit
)

type optionPickerLoadedMsg struct {
	gen      int64
	kind     optionPickerKind
	title    string
	items    []OptionItem
	emptyMsg string
	err      error
}

// optionPickerState 管理输入框上方的统一单焦点交互选择器，支持异步加载、模糊过滤与视口滚动。
type optionPickerState struct {
	active          bool
	loading         bool
	loadGen         int64
	loadCancel      context.CancelFunc
	kind            optionPickerKind
	title           string
	items           []OptionItem
	filtered        []OptionItem
	filter          string
	selected        int
	offset          int
	pageSize        int
	renderedVisible bool
	renderedValue   string
}

func (p *optionPickerState) clearRendered() {
	p.renderedVisible = false
	p.renderedValue = ""
}

func (p *optionPickerState) close() {
	p.loadGen++
	p.loading = false
	if p.loadCancel != nil {
		p.loadCancel()
		p.loadCancel = nil
	}
	p.active = false
	p.kind = pickerNone
	p.title = ""
	p.items = nil
	p.filtered = nil
	p.filter = ""
	p.selected = 0
	p.offset = 0
	p.clearRendered()
}

func (p *optionPickerState) open(kind optionPickerKind, title string, items []OptionItem, pageSize int) {
	p.close()
	p.active = true
	p.kind = kind
	p.title = title
	p.items = slices.Clone(items)
	p.pageSize = pageSize
	p.refilter(true)
}

func (p *optionPickerState) visibleRows(maxRows int) int {
	if maxRows <= 0 {
		return 0
	}
	if maxRows == 1 {
		return 1
	}
	return min(maxOptionPickerRows, maxRows-1)
}

func (p *optionPickerState) clampSelection() {
	win := max(1, min(maxOptionPickerRows, p.pageSize))
	p.selected, p.offset = clampScrollWindow(p.selected, p.offset, len(p.filtered), win)
}

func (p *optionPickerState) move(delta int, pageSize int) {
	p.pageSize = pageSize
	if n := len(p.filtered); n > 0 {
		p.selected = wrapIndex(p.selected, delta, n)
		p.clampSelection()
		p.clearRendered()
	}
}

func (p *optionPickerState) refilter(preferActive bool) {
	p.filtered = filterOptionItems(p.items, p.filter)
	p.selected, p.offset = 0, 0
	p.clearRendered()
	if preferActive && strings.TrimSpace(p.filter) == "" {
		for i, item := range p.filtered {
			if item.Active {
				p.selected = i
				break
			}
		}
	}
	p.clampSelection()
}

func (p *optionPickerState) setFilter(raw string, pageSize int) {
	p.filter = SanitizeInline(raw)
	p.pageSize = pageSize
	p.refilter(p.filter == "")
}

func (p *optionPickerState) backspaceFilter(pageSize int) {
	if p.filter == "" {
		return
	}
	_, sz := utf8.DecodeLastRuneInString(p.filter)
	p.setFilter(p.filter[:len(p.filter)-sz], pageSize)
}

func (p *optionPickerState) selectedItem() (OptionItem, bool) {
	if !p.active || p.loading || len(p.filtered) == 0 {
		return OptionItem{}, false
	}
	p.clampSelection()
	return p.filtered[p.selected], true
}

func (p *optionPickerState) render(width, maxRows int, pal Palette, msg i18n.Messages) string {
	p.clearRendered()
	if !p.active || maxRows <= 0 {
		return ""
	}
	w := max(4, width)
	title := SanitizeInline(p.title)
	headerText := "▸ " + title
	if p.filter != "" {
		headerText += "  filter: " + p.filter
	} else if !p.loading {
		headerText += " · " + msg.KeyHintOptionPicker
	}

	if p.loading {
		return renderOptionPickerStatus(title, headerText, msg.PickerLoading, w, maxRows, pal)
	}
	if len(p.filtered) == 0 {
		return renderOptionPickerStatus(title, headerText, msg.PickerNoMatch, w, maxRows, pal)
	}

	showHeader := maxRows >= 2
	win := p.visibleRows(maxRows)
	p.pageSize = win
	p.clampSelection()
	visible := min(len(p.filtered)-p.offset, win)
	if visible <= 0 {
		return ""
	}

	colW := optionLabelColWidth(p.filtered, w)
	rows := make([]string, 0, visible+1)
	if showHeader {
		rows = append(rows, pal.Muted.Render(FitWidth(headerText, w)))
	}
	for i := 0; i < visible; i++ {
		idx := p.offset + i
		if idx == p.selected {
			p.renderedVisible = true
			p.renderedValue = p.filtered[idx].Value
		}
		rows = append(rows, renderOptionRow(p.filtered[idx], idx == p.selected, w, colW, pal))
	}
	return strings.Join(rows, "\n")
}

func renderOptionPickerStatus(title, headerText, status string, width, maxRows int, pal Palette) string {
	if maxRows == 1 {
		return pal.Muted.Render(FitWidth("▸ "+title+" · "+status, width))
	}
	return pal.Muted.Render(FitWidth(headerText, width)) + "\n" + pal.Muted.Render(FitWidth("  "+status, width))
}

func optionLabelColWidth(items []OptionItem, width int) int {
	maxLabel := 0
	for _, it := range items {
		if lw := ansi.StringWidth(SanitizeInline(it.Label)); lw > maxLabel {
			maxLabel = lw
		}
	}
	capW := max(12, width/2)
	return min(maxLabel+2, capW)
}

func renderOptionRow(item OptionItem, selected bool, width, colW int, pal Palette) string {
	prefix := "  "
	if selected {
		prefix = "▸ "
	}
	marker := "  "
	if item.Active {
		marker = "● "
	}
	label := SanitizeInline(item.Label)
	desc := SanitizeInline(item.Description)
	const leadW = 4 // len("▸ ") + len("● ")

	if desc == "" || leadW+colW >= width {
		joined := label
		if desc != "" {
			joined += " · " + desc
		}
		plain := FitWidth(prefix+marker+joined, width)
		if selected {
			return pal.Select.Padding(0, 0).Render(plain)
		}
		if item.Disabled {
			return pal.Muted.Render(plain)
		}
		if item.Active {
			rest := FitWidth(joined, max(1, width-leadW))
			return prefix + pal.OK.Render(marker) + pal.Heading.Render(rest)
		}
		return pal.Heading.Render(plain)
	}

	fittedLabel := FitWidth(label, max(2, colW-2))
	pad := max(2, colW-ansi.StringWidth(fittedLabel))
	labelCell := fittedLabel + strings.Repeat(" ", pad)
	descW := width - leadW - ansi.StringWidth(labelCell)
	fittedDesc := FitWidth(desc, descW)
	if selected {
		// 剥离左右内边距，使选中行与未选中行的主列、说明列严格左对齐。
		return pal.Select.Padding(0, 0).Render(prefix + marker + labelCell + fittedDesc)
	}
	markerRendered := marker
	if item.Active {
		markerRendered = pal.OK.Render(marker)
	}
	labelRendered := pal.Heading.Render(labelCell)
	if item.Disabled {
		labelRendered = pal.Muted.Render(labelCell)
	}
	return prefix + markerRendered + labelRendered + pal.Muted.Render(fittedDesc)
}

func filterOptionItems(items []OptionItem, query string) []OptionItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return slices.Clone(items)
	}
	var tiers [4][]OptionItem
	for _, it := range items {
		val := strings.ToLower(it.Value)
		lbl := strings.ToLower(it.Label)
		desc := strings.ToLower(it.Description)
		switch {
		case strings.HasPrefix(lbl, q) || strings.HasPrefix(val, q):
			tiers[0] = append(tiers[0], it)
		case strings.Contains(lbl, q) || strings.Contains(val, q):
			tiers[1] = append(tiers[1], it)
		case strings.Contains(desc, q):
			tiers[2] = append(tiers[2], it)
		default:
			if _, ok := subseqScore(lbl+" "+val+" "+desc, q); ok {
				tiers[3] = append(tiers[3], it)
			}
		}
	}
	out := make([]OptionItem, 0, len(items))
	for _, bucket := range tiers {
		out = append(out, bucket...)
	}
	return out
}

func (m *Model) optionPickerRowBudget() int {
	return m.pickerPageBudget(maxOptionPickerRows + 1)
}

func (m *Model) optionPickerVisibleBudget() int {
	return m.optionPicker.visibleRows(m.optionPickerRowBudget())
}

func (m *Model) optionPickerVisible() bool {
	if m.focus != focusInput || m.quitting {
		return false
	}
	return m.optionPicker.active && m.optionPickerRowBudget() > 0
}

func (m *Model) closeAllPickers() {
	m.effortPicker.close()
	m.optionPicker.close()
	m.initPickerGuard.clearShown()
	m.atPicker.cancelLoad()
	m.atPicker.close()
	m.slashPicker.reset()
	m.slashPicker.dismiss()
}

func (m *Model) startOptionPickerLoad(kind optionPickerKind, title, emptyMsg string, listFn func(context.Context) ([]OptionItem, error)) tea.Cmd {
	m.closeAllPickers()
	m.optionPicker.active = true
	m.optionPicker.loading = true
	m.optionPicker.kind = kind
	m.optionPicker.title = title
	m.optionPicker.pageSize = m.optionPickerVisibleBudget()

	gen := m.optionPicker.loadGen
	lCtx, cancel := context.WithTimeout(m.hookCtx(), optionListTimeout)
	m.optionPicker.loadCancel = cancel
	return func() tea.Msg {
		defer cancel()
		items, err := listFn(lCtx)
		return optionPickerLoadedMsg{
			gen:      gen,
			kind:     kind,
			title:    title,
			items:    items,
			emptyMsg: emptyMsg,
			err:      err,
		}
	}
}

func (m *Model) handleOptionPickerLoaded(msg optionPickerLoadedMsg) tea.Cmd {
	if msg.gen != m.optionPicker.loadGen || !m.optionPicker.loading || m.focus != focusInput || m.quitting {
		return nil
	}
	m.optionPicker.loading = false
	if m.optionPicker.loadCancel != nil {
		m.optionPicker.loadCancel()
		m.optionPicker.loadCancel = nil
	}
	if msg.err != nil {
		m.optionPicker.close()
		return m.printLine(m.pal.Err, "✗ "+SanitizeInline(msg.err.Error()))
	}
	if len(msg.items) == 0 {
		m.optionPicker.close()
		return m.printLine(m.pal.Muted, "▸ "+msg.emptyMsg)
	}
	m.optionPicker.items = slices.Clone(msg.items)
	m.optionPicker.pageSize = m.optionPickerVisibleBudget()
	m.optionPicker.refilter(m.optionPicker.filter == "")
	return nil
}

func (m *Model) rearmInitPickerGuard() {
	if m.optionPicker.kind == pickerInit {
		m.initPickerGuard.markShown(m.nowTime())
	}
}

func (m *Model) handleOptionPickerKey(k tea.Key) (tea.Cmd, bool) {
	if !m.optionPicker.active && !m.optionPicker.loading {
		return nil, false
	}
	switch {
	case isPlainEsc(k):
		m.optionPicker.close()
		m.initPickerGuard.clearShown()
		return nil, true

	case isPickerPrevKey(k):
		m.optionPicker.move(-1, m.optionPickerVisibleBudget())
		m.rearmInitPickerGuard()
		return nil, true

	case isPickerNextKey(k):
		m.optionPicker.move(1, m.optionPickerVisibleBudget())
		m.rearmInitPickerGuard()
		return nil, true

	case isPlainEnter(k):
		if !m.optionPickerVisible() {
			return nil, true
		}
		item, ok := m.optionPicker.selectedItem()
		if !ok {
			return nil, true
		}
		if m.optionPicker.kind == pickerInit {
			if k.IsRepeat || !m.optionPicker.renderedVisible || m.optionPicker.renderedValue != item.Value {
				return nil, true
			}
			if !m.initPickerGuard.allow("enter", false, m.nowTime()) {
				return nil, true
			}
		}
		kind := m.optionPicker.kind
		m.optionPicker.close()
		m.initPickerGuard.clearShown()
		return m.confirmOptionPicker(kind, item), true

	case isPlainBackspace(k):
		m.optionPicker.backspaceFilter(m.optionPickerVisibleBudget())
		m.rearmInitPickerGuard()
		return nil, true

	case k.Code == 'u' && k.Mod == tea.ModCtrl && k.Text == "":
		m.optionPicker.setFilter("", m.optionPickerVisibleBudget())
		m.rearmInitPickerGuard()
		return nil, true
	}

	if (k.Mod == 0 || k.Mod == tea.ModShift) && k.Text != "" {
		clean := SanitizeInline(k.Text)
		if clean != "" {
			m.optionPicker.setFilter(m.optionPicker.filter+clean, m.optionPickerVisibleBudget())
			m.rearmInitPickerGuard()
		}
	}
	return nil, true
}
