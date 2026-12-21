package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/permission"
)

func (m *Model) openOptionPickerSync(kind optionPickerKind, title string, items []OptionItem) tea.Cmd {
	m.closeAllPickers()
	m.optionPicker.open(kind, title, items, m.optionPickerVisibleBudget())
	return nil
}

func (m *Model) openProviderPicker() tea.Cmd {
	if m.cfg.Hooks.ListProviders != nil {
		return m.startOptionPickerLoad(pickerProvider, m.msg.PickerTitleProvider, m.msg.PickerEmptyProvider, m.cfg.Hooks.ListProviders)
	}
	if m.cfg.Hooks.OnProvider != nil {
		fn := m.cfg.Hooks.OnProvider
		return m.startHookCmd("/provider", "running", func(ctx context.Context) hookResultMsg {
			newProvider, newModel, out, err := fn(ctx, "")
			return hookResultMsg{cmd: "/provider", out: out, newProvider: newProvider, newModel: newModel, err: err}
		})
	}
	return m.printLine(m.pal.Muted, fmt.Sprintf(m.msg.SlashProviderFmt, nameOrDefault(m.cfg.ProviderName), nameOrDefault(m.cfg.ModelName)))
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
		if item.Action == OptionActionSwitchProvider {
			return m.openProviderPicker()
		}
		return m.runModelSwitch(item.Value)
	case pickerProvider:
		return m.runProviderSwitch(item.Value)
	case pickerMode:
		return m.runModeSwitch(item.Value)
	case pickerResume:
		return m.runResumeTarget(item.Value)
	case pickerThinking:
		if item.Value == "expand" {
			return m.expandLastThinking()
		}
		return m.handleThinkingSlash(item.Value)
	case pickerInit:
		if item.Value == "cancel" {
			return m.printLine(m.pal.Muted, "▸ "+m.msg.SlashInitCancelled)
		}
		return m.runInitCommand(item.Value)
	default:
		return nil
	}
}
