package ui

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/HeShen-1/minicode/internal/attach"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
)

const (
	// MaxAttachmentsPerTurn 限制单轮随消息发送的最大图片数量。
	MaxAttachmentsPerTurn = 4
	// MaxAttachmentTurnBytes 限制单轮附件解码后的总字节数（8 MiB）。
	MaxAttachmentTurnBytes = 8 << 20
	attachLoadTimeout      = 5 * time.Second
)

type attachLoadedMsg struct {
	epoch  int64
	loadID int64
	source string
	result attach.Result
	err    error
}

type attachmentState struct {
	epoch   int64
	items   []llm.ImageData
	loading bool
	loadID  int64
	cancel  context.CancelFunc
}

func (s *attachmentState) advanceEpoch() {
	s.epoch++
	s.cancelLoad()
}

func (s *attachmentState) cancelLoad() {
	s.loadID++
	s.loading = false
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

func (s *attachmentState) clear() {
	s.advanceEpoch()
	s.items = nil
}

func (s *attachmentState) takeAll() []llm.ImageData {
	if len(s.items) == 0 {
		return nil
	}
	out := s.items
	s.items = nil
	return out
}

func (s *attachmentState) removeAt(oneBased int) bool {
	if oneBased < 1 || oneBased > len(s.items) {
		return false
	}
	idx := oneBased - 1
	s.items = append(s.items[:idx], s.items[idx+1:]...)
	return true
}

func (s *attachmentState) removeLast() bool {
	if len(s.items) == 0 {
		return false
	}
	s.items = s.items[:len(s.items)-1]
	return true
}

func (s *attachmentState) totalBytes() int {
	total := 0
	for _, item := range s.items {
		total += imageByteSize(item)
	}
	return total
}

func (s *attachmentState) hasStrip() bool {
	return s.loading || len(s.items) > 0
}

func imageByteSize(img llm.ImageData) int {
	n := base64.StdEncoding.DecodedLen(len(img.Base64))
	if strings.HasSuffix(img.Base64, "==") {
		n -= 2
	} else if strings.HasSuffix(img.Base64, "=") {
		n--
	}
	if n < 0 {
		return 0
	}
	return n
}

func formatByteSize(b int) string {
	if b < 1024 {
		return fmt.Sprintf("%d B", b)
	}
	if b < 1024*1024 {
		kib := (b + 512) / 1024
		return fmt.Sprintf("%d KiB", max(1, kib))
	}
	return fmt.Sprintf("%.1f MiB", float64(b)/(1024*1024))
}

func formatAttachmentChips(items []llm.ImageData) string {
	chips := make([]string, 0, len(items))
	for i, img := range items {
		name := strings.TrimSpace(SanitizeInline(img.Name))
		if name == "" {
			name = "image"
		}
		chips = append(chips, fmt.Sprintf("[%d: %s · %s]", i+1, name, formatByteSize(imageByteSize(img))))
	}
	return strings.Join(chips, " ")
}

func (m *Model) renderAttachStrip() string {
	if !m.attach.hasStrip() {
		return ""
	}
	var text string
	if len(m.attach.items) == 0 {
		text = "▸ " + m.msg.AttachLoading
	} else {
		text = fmt.Sprintf("▸ %s: %s  (%s)", m.msg.AttachLabel, formatAttachmentChips(m.attach.items), m.msg.AttachClearHint)
		if m.attach.loading {
			text += " · " + m.msg.AttachLoading
		}
	}
	return m.pal.Muted.Render(FitWidth(text, m.width))
}

func formatCommittedAttachments(items []llm.ImageData, width int, pal Palette, msg i18n.Messages) string {
	if len(items) == 0 {
		return ""
	}
	line := fmt.Sprintf("  ▸ %s: %s", msg.AttachLabel, formatAttachmentChips(items))
	return pal.Muted.Render(FitWidth(line, width))
}

func (m *Model) startPasteImage() tea.Cmd {
	if len(m.attach.items) >= MaxAttachmentsPerTurn {
		return m.printLine(m.pal.Err, "✗ "+fmt.Sprintf(m.msg.AttachTooManyFmt, MaxAttachmentsPerTurn))
	}
	if m.cfg.PasteImage == nil {
		return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, "/paste"))
	}
	return m.launchAttachLoad("paste", m.cfg.PasteImage)
}

func (m *Model) startAttachFile(rawPath string) tea.Cmd {
	if len(m.attach.items) >= MaxAttachmentsPerTurn {
		return m.printLine(m.pal.Err, "✗ "+fmt.Sprintf(m.msg.AttachTooManyFmt, MaxAttachmentsPerTurn))
	}
	if m.cfg.AttachFile == nil {
		return m.printLine(m.pal.Warn, "▸ "+fmt.Sprintf(m.msg.SlashHookUnavailableFmt, "/attach"))
	}
	fn := m.cfg.AttachFile
	return m.launchAttachLoad(rawPath, func(ctx context.Context) (attach.Result, error) {
		return fn(ctx, rawPath)
	})
}

func (m *Model) launchAttachLoad(source string, fn func(context.Context) (attach.Result, error)) tea.Cmd {
	m.attach.cancelLoad()
	m.attach.loadID++
	epoch := m.attach.epoch
	id := m.attach.loadID
	m.attach.loading = true
	lCtx, cancel := context.WithTimeout(m.hookCtx(), attachLoadTimeout)
	m.attach.cancel = cancel
	return func() tea.Msg {
		defer cancel()
		res, err := fn(lCtx)
		return attachLoadedMsg{epoch: epoch, loadID: id, source: source, result: res, err: err}
	}
}

func (m *Model) handleAttachLoaded(msg attachLoadedMsg) tea.Cmd {
	if msg.epoch != m.attach.epoch || msg.loadID != m.attach.loadID || !m.attach.loading {
		return nil
	}
	m.attach.loading = false
	if m.attach.cancel != nil {
		m.attach.cancel()
		m.attach.cancel = nil
	}

	err := msg.err
	if err == nil {
		err = msg.result.Err
	}
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err != nil || msg.result.Image == nil {
		return m.printAttachFailure(err)
	}
	if len(m.attach.items) >= MaxAttachmentsPerTurn {
		return m.printLine(m.pal.Err, "✗ "+fmt.Sprintf(m.msg.AttachTooManyFmt, MaxAttachmentsPerTurn))
	}
	img := *msg.result.Image
	if m.attach.totalBytes()+imageByteSize(img) > MaxAttachmentTurnBytes {
		return m.printLine(m.pal.Err, "✗ "+fmt.Sprintf(m.msg.AttachTotalBytesFmt, formatByteSize(MaxAttachmentTurnBytes)))
	}
	m.attach.items = append(m.attach.items, img)
	return nil
}

func (m *Model) printAttachFailure(err error) tea.Cmd {
	switch {
	case errors.Is(err, attach.ErrNoClipboardTool):
		return m.printLine(m.pal.Warn, "▸ "+m.msg.AttachNoClipboardTool)
	case errors.Is(err, attach.ErrClipboardNoImage):
		return m.printLine(m.pal.Warn, "▸ "+m.msg.AttachNoClipboardImage)
	case errors.Is(err, context.DeadlineExceeded):
		return m.printLine(m.pal.Err, "✗ "+m.msg.AttachTimeout)
	case errors.Is(err, attach.ErrImageTooLarge):
		return m.printLine(m.pal.Err, "✗ "+m.msg.AttachTooLarge)
	case errors.Is(err, attach.ErrImageTooManyPixels):
		return m.printLine(m.pal.Err, "✗ "+m.msg.AttachTooManyPixels)
	case errors.Is(err, attach.ErrUnsupportedImage):
		return m.printLine(m.pal.Err, "✗ "+m.msg.AttachUnsupported)
	case errors.Is(err, attach.ErrPathInvalid):
		return m.printLine(m.pal.Err, "✗ "+m.msg.AttachPathInvalid)
	case err != nil:
		return m.printLine(m.pal.Err, "✗ "+fmt.Sprintf(m.msg.AttachFailedFmt, SanitizeInline(err.Error())))
	default:
		return m.printLine(m.pal.Err, "✗ "+m.msg.AttachUnsupported)
	}
}

func (m *Model) handleAttachmentKey(k tea.Key) (tea.Cmd, bool) {
	if isImagePasteKey(k) {
		return m.startPasteImage(), true
	}
	if isPlainBackspace(k) && m.input.Value() == "" && m.attach.removeLast() {
		return nil, true
	}
	return nil, false
}

func (m *Model) handleAttachSlash(arg string) tea.Cmd {
	fields := strings.Fields(arg)
	if len(fields) == 0 || strings.EqualFold(fields[0], "list") {
		if len(m.attach.items) == 0 {
			return m.printLine(m.pal.Muted, m.msg.AttachNone+" · "+m.msg.AttachUsage)
		}
		return m.printLine(m.pal.Muted, fmt.Sprintf("▸ %s: %s · %s", m.msg.AttachLabel, formatAttachmentChips(m.attach.items), m.msg.AttachUsage))
	}
	if len(fields) == 1 && strings.EqualFold(fields[0], "clear") {
		if len(m.attach.items) == 0 && !m.attach.loading {
			return m.printLine(m.pal.Muted, m.msg.AttachNone)
		}
		m.attach.clear()
		return m.printLine(m.pal.OK, "✓ "+m.msg.AttachCleared)
	}
	if strings.EqualFold(fields[0], "rm") {
		if len(fields) != 2 {
			return m.printLine(m.pal.Err, "✗ "+m.msg.AttachUsage)
		}
		idx, err := strconv.Atoi(fields[1])
		if err != nil {
			return m.printLine(m.pal.Err, "✗ "+m.msg.AttachUsage)
		}
		if !m.attach.removeAt(idx) {
			return m.printLine(m.pal.Err, "✗ "+fmt.Sprintf(m.msg.AttachRemoveRangeFmt, idx, len(m.attach.items)))
		}
		return m.printLine(m.pal.OK, "✓ "+fmt.Sprintf(m.msg.AttachRemovedFmt, idx))
	}
	return m.startAttachFile(arg)
}

func (m *Model) handlePasteSlash(arg string) tea.Cmd {
	if strings.TrimSpace(arg) != "" {
		return m.printLine(m.pal.Err, "✗ "+m.msg.AttachPasteUsage)
	}
	return m.startPasteImage()
}

func (m *Model) submitAttachmentsOnly() tea.Cmd {
	if m.running || m.hookBusy {
		return m.printLine(m.pal.Warn, "▸ "+m.msg.SlashBusyBlocked)
	}
	m.slashPicker.reset()
	m.atPicker.cancelLoad()
	m.atPicker.close()
	return m.startTurn(m.msg.AttachDefaultPrompt)
}

func (m *Model) hasQueuedLine() bool {
	return strings.TrimSpace(SanitizeInline(m.queuedPrompt)) != "" || strings.TrimSpace(SanitizeInline(m.retainedDraft)) != ""
}

func (m *Model) pickerPageBudget(maxRows int) int {
	budget := max(1, m.height)
	used := min(budget, lineCount(m.input.View()))
	if used < budget {
		used++
	}
	if m.hasQueuedLine() && used < budget {
		used++
	}
	if m.attach.hasStrip() && used < budget {
		used++
	}
	if used < budget {
		used++
	}
	if budget >= 6 && used < budget {
		used++
	}
	avail := budget - used
	if budget >= 6 {
		avail = (budget - 1) - used
	}
	return min(maxRows, max(0, avail))
}

func isImagePasteKey(k tea.Key) bool {
	if k.IsRepeat || k.Text != "" {
		return false
	}
	return k.Code == 'v' && (k.Mod == tea.ModCtrl || k.Mod == tea.ModAlt)
}

func isPlainBackspace(k tea.Key) bool {
	return k.Code == tea.KeyBackspace && k.Mod == 0 && k.Text == ""
}
