package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
)

func (m *Model) openOptionPickerSync(kind optionPickerKind, title string, items []OptionItem) tea.Cmd {
	m.atPicker.cancelLoad()
	m.atPicker.close()
	m.slashPicker.reset()
	m.slashPicker.dismiss()
	m.optionPicker.open(kind, title, items, m.optionPickerVisibleBudget())
	return nil
}

func (m *Model) openEffortPicker() tea.Cmd {
	cur := m.currentEffort()
	descs := map[string]string{
		"off":    m.msg.EffortDescOff,
		"low":    m.msg.EffortDescLow,
		"medium": m.msg.EffortDescMedium,
		"high":   m.msg.EffortDescHigh,
		"xhigh":  m.msg.EffortDescXHigh,
		"max":    m.msg.EffortDescMax,
	}
	items := make([]OptionItem, 0, len(validEffortLevels))
	for _, lvl := range validEffortLevels {
		items = append(items, OptionItem{
			Value:       lvl,
			Label:       lvl,
			Description: descs[lvl],
			Active:      lvl == cur,
		})
	}
	return m.openOptionPickerSync(pickerEffort, m.msg.PickerTitleEffort, items)
}

func (m *Model) openModePicker() tea.Cmd {
	cur := m.currentMode()
	items := []OptionItem{
		{Value: string(permission.ModeDefault), Label: string(permission.ModeDefault), Description: m.msg.ModeDescDefault, Active: cur == permission.ModeDefault},
		{Value: string(permission.ModeWork), Label: string(permission.ModeWork), Description: m.msg.ModeDescWork, Active: cur == permission.ModeWork},
		{Value: string(permission.ModePlan), Label: string(permission.ModePlan), Description: m.msg.ModeDescPlan, Active: cur == permission.ModePlan},
		{Value: string(permission.ModeYolo), Label: string(permission.ModeYolo), Description: m.msg.ModeDescYolo, Active: cur == permission.ModeYolo},
	}
	return m.openOptionPickerSync(pickerMode, m.msg.PickerTitleMode, items)
}

func (m *Model) openLangPicker() tea.Cmd {
	items := []OptionItem{
		{Value: string(i18n.LangEN), Label: "en · English", Description: m.msg.PickerLangENDesc, Active: m.lang == i18n.LangEN},
		{Value: string(i18n.LangZH), Label: "zh · 简体中文", Description: m.msg.PickerLangZHDesc, Active: m.lang == i18n.LangZH},
	}
	return m.openOptionPickerSync(pickerLang, m.msg.PickerTitleLang, items)
}

func (m *Model) openThinkingPicker() tea.Cmd {
	hasLast := strings.TrimSpace(m.lastThinkingText) != ""
	expandDesc := m.msg.PickerThinkingExpandDesc
	if !hasLast {
		expandDesc = m.msg.ThoughtExpandEmpty
	}
	items := []OptionItem{
		{Value: "expand", Label: m.msg.PickerThinkingExpand, Description: expandDesc, Disabled: !hasLast},
		{Value: "on", Label: "on", Description: m.msg.PickerThinkingOnDesc, Active: m.expandThinking},
		{Value: "off", Label: "off", Description: m.msg.PickerThinkingOffDesc, Active: !m.expandThinking},
	}
	return m.openOptionPickerSync(pickerThinking, m.msg.PickerTitleThinking, items)
}

func (m *Model) confirmOptionPicker(kind optionPickerKind, item OptionItem) tea.Cmd {
	switch kind {
	case pickerModel:
		return m.runModelSwitch(item.Value)
	case pickerEffort:
		return m.runEffortSwitch(item.Value)
	case pickerMode:
		return m.runModeSwitch(item.Value)
	case pickerResume:
		return m.runResumeTarget(item.Value)
	case pickerLang:
		lang, err := i18n.ParseLang(item.Value)
		if err != nil {
			return m.printLine(m.pal.Err, fmt.Sprintf("✗ %s · %s", SanitizeInline(err.Error()), m.msg.SlashLangUsage))
		}
		m.setLang(lang)
		return m.printLine(m.pal.OK, "✓ "+m.msg.SlashLangChanged)
	case pickerThinking:
		if item.Value == "expand" {
			return m.expandLastThinking()
		}
		return m.handleThinkingSlash(item.Value)
	default:
		return nil
	}
}
