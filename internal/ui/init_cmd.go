package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/runner"
)

// InitPlan 描述宿主为 /init 准备好的执行计划：若 NeedsConfirm 为 true，
// 界面先弹内联选择器请用户确认增量更新、重新生成或取消，绝不静默覆写既有 AGENTS.md。
type InitPlan struct {
	NeedsConfirm bool
	Display      string                    // 写入用户 scrollback 的简短展示行（如 "/init" / "/init update"）
	Prompt       string                    // 发送给 runner.TurnRequest 的完整结构化初始化提示词
	WritePolicy  *runner.WriteTargetPolicy // 下沉到工具真实落盘边界的防覆写/防符号链接约束
}

func parseInitMode(arg string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "":
		return "", true
	case "update":
		return "update", true
	case "overwrite":
		return "overwrite", true
	default:
		return "", false
	}
}

func (m *Model) handleInitSlash(arg string) tea.Cmd {
	mode, ok := parseInitMode(arg)
	if !ok {
		return m.printLine(m.pal.Err, "✗ "+m.msg.SlashInitUsage)
	}
	return m.runInitCommand(mode)
}

func (m *Model) runInitCommand(mode string) tea.Cmd {
	if m.running || m.hookBusy {
		return m.printLine(m.pal.Warn, "▸ "+m.msg.SlashBusyBlocked)
	}
	if m.cfg.Hooks.OnInit == nil {
		return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, "/init"))
	}
	fn := m.cfg.Hooks.OnInit
	return m.startHookCmd("/init", "running", func(ctx context.Context) hookResultMsg {
		plan, err := fn(ctx, mode)
		return hookResultMsg{cmd: "/init", initPlan: &plan, err: err}
	})
}

func (m *Model) openInitPicker() tea.Cmd {
	if m.optionPickerVisibleBudget() <= 0 {
		m.closeAllPickers()
		return m.printStyled(m.pal.Warn, "▸ "+m.msg.SlashInitViewportTooSmall, false)
	}
	items := []OptionItem{
		{Value: "update", Label: m.msg.InitOptUpdate, Description: m.msg.InitOptUpdateDesc},
		{Value: "overwrite", Label: m.msg.InitOptOverwrite, Description: m.msg.InitOptOverwriteDesc},
		{Value: "cancel", Label: m.msg.InitOptCancel, Description: m.msg.InitOptCancelDesc},
	}
	cmd := m.openOptionPickerSync(pickerInit, m.msg.PickerTitleInit, items)
	m.initPickerGuard.markShown(m.nowTime())
	return cmd
}

func (m *Model) handleInitHookResult(msg hookResultMsg) tea.Cmd {
	if msg.initPlan == nil {
		return nil
	}
	if msg.initPlan.NeedsConfirm {
		return m.openInitPicker()
	}
	prompt := strings.TrimSpace(msg.initPlan.Prompt)
	if prompt == "" {
		return m.printLine(m.pal.Err, "✗ "+m.msg.SlashInitUsage)
	}
	display := strings.TrimSpace(SanitizeInline(msg.initPlan.Display))
	if display == "" {
		display = "/init"
	}
	if m.running {
		return m.printLine(m.pal.Warn, "▸ "+m.msg.SlashBusyBlocked)
	}
	// /init 由宿主生成的结构化提示词驱动：不消费暂存附件，禁用 @file 展开防工作区文件名注入，并透传写入前置约束。
	return m.startTurnRequest(display, runner.TurnRequest{
		SessionID:      m.cfg.SessionID,
		Prompt:         prompt,
		SkipReferences: true,
		WritePolicy:    msg.initPlan.WritePolicy,
	})
}
