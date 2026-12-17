package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/ui"
)

func (h uiHost) undo(ctx context.Context) (string, error) {
	msg := i18n.For(h.currentLang())
	res, err := h.engine.UndoLastTurn(ctx)
	if errors.Is(err, runner.ErrNothingToUndo) {
		return msg.SlashUndoEmpty, nil
	}
	if errors.Is(err, runner.ErrUndoReadOnlyMode) {
		return "", errors.New(msg.SlashUndoPlanBlocked)
	}
	if errors.Is(err, runner.ErrUndoPartialFailure) {
		return "", errors.New(formatUndoPartialFailure(res, h.currentLang()))
	}
	if errors.Is(err, runner.ErrUndoConflict) {
		return "", errors.New(formatUndoConflict(res, h.currentLang()))
	}
	if err != nil {
		return "", err
	}
	return formatUndoSummary(res, msg), nil
}

func formatUndoSummary(res runner.UndoResult, msg i18n.Messages) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s",
		fmt.Sprintf(msg.SlashUndoRestoredFmt, res.Turn),
		fmt.Sprintf(msg.SlashUndoRemainingFmt, res.Remaining),
	)
	if len(res.Restored) > 0 {
		fmt.Fprintf(&b, "\n  %s: %s", msg.SlashUndoLabelRestored, joinSanitizedPaths(res.Restored))
	}
	if len(res.Removed) > 0 {
		fmt.Fprintf(&b, "\n  %s: %s", msg.SlashUndoLabelRemoved, joinSanitizedPaths(res.Removed))
	}
	if res.HadCommands {
		fmt.Fprintf(&b, "\n  %s", msg.SlashUndoCommandsWarn)
	}
	return b.String()
}

func formatUndoConflict(res runner.UndoResult, lang i18n.Lang) string {
	msg := i18n.For(lang)
	var b strings.Builder
	fmt.Fprintf(&b, msg.SlashUndoConflictFmt, res.Turn)
	for _, c := range res.Conflicts {
		fmt.Fprintf(&b, "\n  %s (%s)", ui.SanitizeInline(c.Path), localizeUndoConflictReason(c.Reason, lang))
	}
	return b.String()
}

// formatUndoPartialFailure 如实列出阶段二中途失败前已完成恢复/删除的路径及剩余未完成条目，
// 绝不伪称「未修改任何文件」。
func formatUndoPartialFailure(res runner.UndoResult, lang i18n.Lang) string {
	msg := i18n.For(lang)
	var b strings.Builder
	fmt.Fprintf(&b, msg.SlashUndoPartialFmt, res.Turn)
	if len(res.Restored) > 0 {
		fmt.Fprintf(&b, "\n  %s: %s", msg.SlashUndoLabelRestored, joinSanitizedPaths(res.Restored))
	}
	if len(res.Removed) > 0 {
		fmt.Fprintf(&b, "\n  %s: %s", msg.SlashUndoLabelRemoved, joinSanitizedPaths(res.Removed))
	}
	for _, c := range res.Conflicts {
		fmt.Fprintf(&b, "\n  %s (%s)", ui.SanitizeInline(c.Path), localizeUndoConflictReason(c.Reason, lang))
	}
	if res.HadCommands {
		fmt.Fprintf(&b, "\n  %s", msg.SlashUndoCommandsWarn)
	}
	return b.String()
}

func localizeUndoConflictReason(reason string, lang i18n.Lang) string {
	if lang != i18n.LangZH {
		return ui.SanitizeInline(reason)
	}
	switch reason {
	case "modified externally":
		return "已被外部修改"
	case "permissions modified externally":
		return "权限已被外部修改"
	case "file removed externally":
		return "已被外部删除"
	case "replaced by symlink":
		return "已被替换为符号链接"
	case "intermediate path is a symlink":
		return "路径中包含符号链接目录"
	case "workspace root changed":
		return "工作区根目录已变化"
	case "not a regular file":
		return "不是普通文件"
	case "file exceeded checkpoint size limit":
		return "超过单文件检查点大小上限（2 MiB）"
	case "turn exceeded checkpoint memory budget":
		return "超过单轮检查点内存预算（32 MiB）"
	case "turn exceeded checkpoint file count limit":
		return "超过单轮检查点文件数量上限（256）"
	case "not applied after earlier failure":
		return "因前置文件失败未执行，仍在待回滚队列"
	case "restore failed":
		return "恢复失败"
	case "cannot inspect file":
		return "无法读取文件状态"
	case "cannot read file":
		return "无法读取文件内容"
	default:
		return ui.SanitizeInline(reason)
	}
}

func joinSanitizedPaths(paths []string) string {
	clean := make([]string, len(paths))
	for i, p := range paths {
		clean[i] = ui.SanitizeInline(p)
	}
	return strings.Join(clean, ", ")
}
