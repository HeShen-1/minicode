package ui

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
)

const (
	maxAtPickerRows = 6
	atListTimeout   = 3 * time.Second
	atCacheTTL      = 5 * time.Second
)

type atFilesLoadedMsg struct {
	gen   int64
	files []string
	err   error
}

// atPickerState 管理输入框内 @file 异步加载、视口滚动窗口与单焦点开关。
type atPickerState struct {
	files          []string
	loaded         bool
	loadedAt       time.Time
	loading        bool
	loadGen        int64
	loadCancel     context.CancelFunc
	active         bool
	token          string
	line           int
	startRune      int
	endRune        int
	matches        []string
	selected       int
	offset         int
	pageSize       int
	dismissedToken string
	acceptedToken  string
	lastVal        string
	lastLine       int
	lastCol        int
}

func (p *atPickerState) close() {
	p.active, p.matches, p.selected, p.offset = false, nil, 0, 0
}

func (p *atPickerState) cancelLoad() {
	p.loadGen++
	p.loading = false
	if p.loadCancel != nil {
		p.loadCancel()
		p.loadCancel = nil
	}
}

func (p *atPickerState) invalidateFiles() {
	p.cancelLoad()
	p.files, p.loaded, p.loadedAt = nil, false, time.Time{}
}

func (p *atPickerState) dismiss() {
	if p.token != "" {
		p.dismissedToken = p.token
	}
	p.cancelLoad()
	p.close()
}

func (p *atPickerState) sync(ta textarea.Model, listFn func(context.Context) ([]string, error), parentCtx context.Context, now time.Time, pageSize int) tea.Cmd {
	val, lineIdx, colRune := ta.Value(), ta.Line(), ta.Column()
	p.lastVal, p.lastLine, p.lastCol = val, lineIdx, colRune
	p.pageSize = pageSize
	if listFn == nil {
		p.cancelLoad()
		p.close()
		return nil
	}

	tok, startR, endR, query, ok := extractAtToken(val, lineIdx, colRune)
	if !ok {
		p.token, p.dismissedToken, p.acceptedToken = "", "", ""
		p.cancelLoad()
		p.close()
		return nil
	}
	if tok == p.dismissedToken || tok == p.acceptedToken {
		p.token = tok
		p.cancelLoad()
		p.close()
		return nil
	}
	p.dismissedToken, p.acceptedToken = "", ""

	var loadCmd tea.Cmd
	if !p.loaded || (!p.loadedAt.IsZero() && now.Sub(p.loadedAt) >= atCacheTTL) {
		if !p.loading {
			loadCmd = p.startLoadCmd(listFn, parentCtx)
		}
		if !p.loaded {
			p.token, p.line, p.startRune, p.endRune = tok, lineIdx, startR, endR
			p.active = false
			return loadCmd
		}
	}

	p.applyMatches(tok, lineIdx, startR, endR, query)
	return loadCmd
}

func (p *atPickerState) startLoadCmd(listFn func(context.Context) ([]string, error), parentCtx context.Context) tea.Cmd {
	p.cancelLoad()
	gen := p.loadGen
	p.loading = true
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	lCtx, cancel := context.WithTimeout(parentCtx, atListTimeout)
	p.loadCancel = cancel
	return func() tea.Msg {
		defer cancel()
		rawFiles, err := listFn(lCtx)
		return atFilesLoadedMsg{gen: gen, files: rawFiles, err: err}
	}
}

func (p *atPickerState) onLoaded(msg atFilesLoadedMsg, ta textarea.Model, now time.Time, pageSize int) {
	if msg.gen != p.loadGen {
		return
	}
	p.loading = false
	if p.loadCancel != nil {
		p.loadCancel()
		p.loadCancel = nil
	}
	p.pageSize = pageSize
	if msg.err == nil {
		p.files, p.loaded, p.loadedAt = normalizeFileList(msg.files), true, now
	} else if !p.loaded {
		p.close()
		return
	}
	tok, startR, endR, query, ok := extractAtToken(ta.Value(), ta.Line(), ta.Column())
	if !ok || tok == p.dismissedToken || tok == p.acceptedToken {
		p.close()
		return
	}
	p.applyMatches(tok, ta.Line(), startR, endR, query)
}

func (p *atPickerState) applyMatches(tok string, lineIdx, startR, endR int, query string) {
	tokenChanged := tok != p.token
	p.token, p.line, p.startRune, p.endRune = tok, lineIdx, startR, endR
	p.matches = rankFileMatches(p.files, query)
	if len(p.matches) == 0 {
		p.close()
		return
	}
	p.active = true
	if tokenChanged {
		p.selected, p.offset = 0, 0
	}
	p.clampSelection()
}

func (p *atPickerState) visibleWindowRows() int {
	if p.pageSize <= 0 {
		return 1
	}
	return min(maxAtPickerRows, p.pageSize)
}

func (p *atPickerState) clampSelection() {
	if len(p.matches) == 0 {
		p.selected, p.offset = 0, 0
		return
	}
	win := p.visibleWindowRows()
	p.selected = min(max(0, p.selected), len(p.matches)-1)
	if p.selected < p.offset {
		p.offset = p.selected
	} else if p.selected >= p.offset+win {
		p.offset = p.selected - win + 1
	}
	if maxOff := max(0, len(p.matches)-win); p.offset > maxOff {
		p.offset = maxOff
	}
	p.offset = max(0, p.offset)
}

func (p *atPickerState) move(delta int, pageSize int) {
	p.pageSize = pageSize
	if n := len(p.matches); n > 0 {
		p.selected = (p.selected + delta%n + n) % n
		p.clampSelection()
	}
}

func (p *atPickerState) accept(ta *textarea.Model) bool {
	if !p.active || len(p.matches) == 0 {
		return false
	}
	p.clampSelection()
	lines := strings.Split(ta.Value(), "\n")
	if p.line < 0 || p.line >= len(lines) {
		p.close()
		return false
	}
	runes := []rune(lines[p.line])
	startR := min(max(0, p.startRune), len(runes))
	endR := min(max(startR, p.endRune), len(runes))
	replacement := "@" + p.matches[p.selected]
	repRunes := []rune(replacement)
	lines[p.line] = string(runes[:startR]) + replacement + string(runes[endR:])

	ta.SetValue(strings.Join(lines, "\n"))
	// 按逻辑行索引前进，跨过此前 CJK 等宽字符折行产生的多个视觉行后再设逻辑列偏移。
	ta.MoveToBegin()
	for ta.Line() < p.line {
		prevLine, prevOff := ta.Line(), ta.LineInfo().RowOffset
		ta.CursorDown()
		if ta.Line() == prevLine && ta.LineInfo().RowOffset == prevOff {
			break
		}
	}
	ta.SetCursorColumn(startR + len(repRunes))

	p.acceptedToken, p.token = replacement, replacement
	p.lastVal, p.lastLine, p.lastCol = ta.Value(), ta.Line(), ta.Column()
	p.close()
	return true
}

func (p *atPickerState) render(width, maxRows int, pal Palette) string {
	if !p.active || len(p.matches) == 0 || maxRows <= 0 {
		return ""
	}
	p.pageSize = min(maxAtPickerRows, maxRows)
	p.clampSelection()
	visible := min(len(p.matches)-p.offset, p.pageSize)
	if visible <= 0 {
		return ""
	}
	rows := make([]string, 0, visible)
	for i := 0; i < visible; i++ {
		idx := p.offset + i
		if idx == p.selected {
			// pal.Select 含左右各 1 列内边距，提前扣减避免超宽折行。
			rows = append(rows, pal.Select.Render(FitWidth("▸ "+p.matches[idx], max(2, width-2))))
		} else {
			rows = append(rows, pal.Muted.Render(FitWidth("  "+p.matches[idx], max(4, width))))
		}
	}
	return strings.Join(rows, "\n")
}

// extractAtToken 提取光标所在的 @query token；若已输入行号范围（含 :）则不再触发文件补全。
func extractAtToken(val string, lineIdx, colRune int) (token string, startRune, endRune int, query string, ok bool) {
	lines := strings.Split(val, "\n")
	if lineIdx < 0 || lineIdx >= len(lines) {
		return "", 0, 0, "", false
	}
	runes := []rune(lines[lineIdx])
	colRune = min(max(0, colRune), len(runes))
	start := colRune
	for start > 0 && !unicode.IsSpace(runes[start-1]) {
		start--
	}
	if start >= colRune || runes[start] != '@' {
		return "", 0, 0, "", false
	}
	end := colRune
	for end < len(runes) && !unicode.IsSpace(runes[end]) {
		end++
	}
	tok := string(runes[start:end])
	if strings.ContainsRune(tok[1:], ':') {
		return "", 0, 0, "", false
	}
	return tok, start, end, tok[1:], true
}

func normalizeFileList(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		clean := strings.TrimPrefix(strings.TrimSpace(SanitizeInline(p)), "./")
		if clean != "" {
			if _, dup := seen[clean]; !dup {
				seen[clean] = struct{}{}
				out = append(out, clean)
			}
		}
	}
	sort.Strings(out)
	return out
}

func rankFileMatches(files []string, query string) []string {
	if len(files) == 0 {
		return nil
	}
	if query == "" {
		return append([]string(nil), files...)
	}
	type scored struct {
		path  string
		score int
	}
	var hits []scored
	for _, f := range files {
		if sc, ok := scoreFileMatch(f, query); ok {
			hits = append(hits, scored{path: f, score: sc})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if len(hits[i].path) != len(hits[j].path) {
			return len(hits[i].path) < len(hits[j].path)
		}
		return hits[i].path < hits[j].path
	})
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.path
	}
	return out
}

func scoreFileMatch(path, query string) (int, bool) {
	q := strings.ToLower(query)
	base := strings.ToLower(filepath.Base(path))
	full := strings.ToLower(path)
	switch {
	case base == q:
		return 10000, true
	case strings.HasPrefix(base, q):
		return 8000 - utf8.RuneCountInString(base), true
	case strings.Contains(base, q):
		return 6000 - strings.Index(base, q)*10 - utf8.RuneCountInString(base), true
	case strings.Contains(full, q):
		return 4000 - strings.Index(full, q)*5 - utf8.RuneCountInString(full), true
	}
	if gap, ok := subseqScore(base, q); ok {
		return 2000 - gap - utf8.RuneCountInString(base), true
	}
	if gap, ok := subseqScore(full, q); ok {
		return 1000 - gap - utf8.RuneCountInString(full), true
	}
	return 0, false
}

func subseqScore(haystack, needle string) (int, bool) {
	hr, nr := []rune(haystack), []rune(needle)
	hi, ni, gap, lastMatch := 0, 0, 0, -1
	for hi < len(hr) && ni < len(nr) {
		if hr[hi] == nr[ni] {
			if lastMatch >= 0 {
				gap += hi - lastMatch - 1
			}
			lastMatch = hi
			ni++
		}
		hi++
	}
	return gap, ni == len(nr)
}

func (m *Model) atPickerPageBudget() int {
	return m.pickerPageBudget(maxAtPickerRows)
}

func (m *Model) syncAtPicker() tea.Cmd {
	if m.focus != focusInput {
		m.atPicker.cancelLoad()
		m.atPicker.close()
		return nil
	}
	return m.atPicker.sync(m.input, m.cfg.ListFiles, m.parentCtx, m.nowTime(), m.atPickerPageBudget())
}

func (m *Model) syncAtPickerIfNeeded() tea.Cmd {
	if m.focus != focusInput || m.cfg.ListFiles == nil {
		return nil
	}
	if m.input.Value() != m.atPicker.lastVal || m.input.Line() != m.atPicker.lastLine || m.input.Column() != m.atPicker.lastCol {
		return m.atPicker.sync(m.input, m.cfg.ListFiles, m.parentCtx, m.nowTime(), m.atPickerPageBudget())
	}
	return nil
}

func (m *Model) atPickerVisible() bool {
	if m.focus != focusInput || m.quitting || m.optionPicker.active || m.optionPicker.loading || m.effortPicker.active || m.cfg.ListFiles == nil {
		return false
	}
	return m.atPicker.active && len(m.atPicker.matches) > 0 && m.atPickerPageBudget() > 0
}

func (m *Model) handleAtPickerKey(k tea.Key) (tea.Cmd, bool) {
	if !m.atPickerVisible() {
		return nil, false
	}
	switch {
	case k.Code == tea.KeyEsc && k.Mod == 0 && k.Text == "":
		m.atPicker.dismiss()
		return nil, true
	case (k.Code == tea.KeyUp && k.Mod == 0 && k.Text == "") || (k.Code == 'p' && k.Mod == tea.ModCtrl && k.Text == ""):
		m.atPicker.move(-1, m.atPickerPageBudget())
		return nil, true
	case (k.Code == tea.KeyDown && k.Mod == 0 && k.Text == "") || (k.Code == 'n' && k.Mod == tea.ModCtrl && k.Text == ""):
		m.atPicker.move(1, m.atPickerPageBudget())
		return nil, true
	case (k.Code == tea.KeyTab && k.Mod == 0 && k.Text == "") || isPlainEnter(k):
		m.atPicker.accept(&m.input)
		return nil, true
	}
	return nil, false
}
