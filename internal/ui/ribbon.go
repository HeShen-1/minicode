package ui

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/permission"
)

// ToolchainBadge 描述按工作区特征文件按需探测到的运行时版本标签（纯文本，无样式）。
type ToolchainBadge struct {
	Name    string // "go" | "node" | "rust" | "py"
	Version string // 例如 "1.27.0" / "v22.14.0"
}

// WorkspaceMeta 保存启动时有界探测得到的工作区展示元信息（纯文本，无样式）。
type WorkspaceMeta struct {
	DisplayDir string           // 经 ~ 缩写后的显示路径
	GitBranch  string           // 分支名或短 SHA（空表示非 Git 仓库）
	GitDirty   bool             // 存在暂存/未暂存/未跟踪改动
	GitAhead   int              // 领先上游提交数
	GitBehind  int              // 落后上游提交数
	Toolchains []ToolchainBadge // 按工作区特征文件探测到的运行时版本
}

// StartupBannerData 聚合顶部 Starship 启动色带所需的结构化纯文本信息。
type StartupBannerData struct {
	ProviderName string
	ModelName    string
	Effort       string
	Mode         string
	Workspace    WorkspaceMeta
}

func renderPill(text string, st lipgloss.Style, pal Palette) string {
	clean := strings.TrimSpace(SanitizeInline(text))
	if clean == "" {
		return ""
	}
	if pal.Plain {
		return clean
	}
	return st.Render(" " + clean + " ")
}

func renderPillFitted(text string, maxW int, isPath bool, st lipgloss.Style, pal Palette) string {
	clean := strings.TrimSpace(SanitizeInline(text))
	if clean == "" || maxW <= 0 {
		return ""
	}
	pad := 0
	if !pal.Plain {
		pad = 2
	}
	innerMax := maxW - pad
	if innerMax <= 0 {
		return FitWidth(clean, maxW)
	}
	if isPath {
		if strings.HasPrefix(clean, "~/") && ansi.StringWidth(clean) > innerMax && innerMax >= 6 {
			clean = "~/" + FitPathLeft(strings.TrimPrefix(clean, "~/"), innerMax-2)
		} else {
			clean = FitPathLeft(clean, innerMax)
		}
	} else {
		clean = FitWidth(clean, innerMax)
	}
	return renderPill(clean, st, pal)
}

func formatGitBadge(ws WorkspaceMeta, compact bool) (string, bool) {
	branch := strings.TrimSpace(SanitizeInline(ws.GitBranch))
	if branch == "" {
		return "", false
	}
	if compact {
		branch = FitWidth(branch, 16)
	} else {
		branch = FitWidth(branch, 28)
	}
	var b strings.Builder
	b.WriteString("⎇ ")
	b.WriteString(branch)
	if ws.GitDirty {
		b.WriteString(" *")
	}
	if !compact {
		if ws.GitAhead > 0 {
			fmt.Fprintf(&b, " ↑%d", ws.GitAhead)
		}
		if ws.GitBehind > 0 {
			fmt.Fprintf(&b, " ↓%d", ws.GitBehind)
		}
	}
	return b.String(), ws.GitDirty
}

func formatModelBadge(providerName, modelName string) string {
	provider := strings.TrimSpace(SanitizeInline(providerName))
	model := strings.TrimSpace(SanitizeInline(modelName))
	if model == "" {
		model = "default"
	}
	if provider != "" && provider != "default" && !strings.EqualFold(provider, model) {
		return provider + " · " + model
	}
	return model
}

// RenderHeader 保持单行启动头签名兼容，以 Starship 色带胶囊风格渲染（严格单行且 <= width）。
func RenderHeader(modelName, mode, cwd string, width int, pal Palette) string {
	return RenderStartupBanner(StartupBannerData{
		ModelName: modelName,
		Mode:      mode,
		Workspace: WorkspaceMeta{DisplayDir: cwd},
	}, width, 1, pal)
}

// RenderStartupBanner 渲染会话启动时一次性提交的 Starship 多段语义色带：
// 宽屏下呈单行胶囊分段；窄屏下按段落边界优雅折为 1–maxLines 行（默认上限 2 行），
// 每行严格不超过 width，NO_COLOR / Ascii 自动退化为 · 连接纯文本，零乱码。
func RenderStartupBanner(data StartupBannerData, width, maxLines int, pal Palette) string {
	if maxLines <= 0 {
		maxLines = 2
	}
	mode := strings.TrimSpace(SanitizeInline(data.Mode))
	if mode == "" {
		mode = string(permission.ModeDefault)
	}
	eff := normalizeEffortOrDefault(data.Effort)

	// 构造有序语义段：品牌 → 路径 → Git → 运行时 → 模型 → 思考强度 → 模式。
	// 对路径施加上限 max(14, width/3)，并标记尾部核心段（模型/effort/模式），防止极长路径或可选段把它们挤掉（P1-2）。
	type rawSeg struct {
		text      string
		style     lipgloss.Style
		isPath    bool
		maxCap    int
		essential bool
	}
	dirCap := 38
	if width > 0 {
		dirCap = min(44, max(14, width/3))
	}
	modelText := formatModelBadge(data.ProviderName, data.ModelName)
	modelCap := 34
	if width > 0 && width < 52 {
		// 极窄屏下在完整 provider·model 超预算时优先保模型名与 effort/mode 同行完整显示。
		if rawM := strings.TrimSpace(SanitizeInline(data.ModelName)); rawM != "" && ansi.StringWidth(modelText)+18 > width {
			modelText = rawM
		}
		modelCap = max(12, width-16)
	}
	segs := []rawSeg{{text: "minicode", style: pal.PillBrand, essential: true}}
	if dir := strings.TrimSpace(SanitizeInline(data.Workspace.DisplayDir)); dir != "" {
		segs = append(segs, rawSeg{text: dir, style: pal.PillDir, isPath: true, maxCap: dirCap})
	}
	if gitText, dirty := formatGitBadge(data.Workspace, false); gitText != "" {
		st := pal.PillGitClean
		if dirty {
			st = pal.PillGitDirty
		}
		segs = append(segs, rawSeg{text: gitText, style: st, maxCap: 28})
	}
	for i, tc := range data.Workspace.Toolchains {
		if i >= 3 {
			break
		}
		name := strings.TrimSpace(SanitizeInline(tc.Name))
		ver := strings.TrimSpace(SanitizeInline(tc.Version))
		if name == "" || ver == "" {
			continue
		}
		segs = append(segs, rawSeg{text: name + " " + ver, style: pal.PillRuntime, maxCap: 20})
	}
	segs = append(segs, rawSeg{text: modelText, style: pal.PillModel, maxCap: modelCap, essential: true})
	if eff != "" && eff != "off" {
		segs = append(segs, rawSeg{text: "◆ " + eff, style: pal.PillEffort, essential: true})
	}
	segs = append(segs, rawSeg{text: mode, style: pal.ModePill(mode), essential: true})

	sep := " "
	if pal.Plain {
		sep = " · "
	}
	sepW := ansi.StringWidth(sep)

	if width <= 0 {
		out := make([]string, 0, len(segs))
		for _, s := range segs {
			if p := renderPill(s.text, s.style, pal); p != "" {
				out = append(out, p)
			}
		}
		return strings.Join(out, sep)
	}

	renderedPills := make([]string, len(segs))
	pillWidths := make([]int, len(segs))
	for i, s := range segs {
		capW := width
		if s.maxCap > 0 && s.maxCap < capW {
			capW = s.maxCap
		}
		p := renderPillFitted(s.text, capW, s.isPath, s.style, pal)
		if p != "" && ansi.StringWidth(p) > width {
			p = renderPillFitted(s.text, width, s.isPath, s.style, pal)
		}
		renderedPills[i] = p
		pillWidths[i] = ansi.StringWidth(p)
	}

	// 计算每个位置之后剩余核心段（模型/effort/模式）所需宽度（含每段前导分隔符），
	// 用于在最后一行（即使该行为空或正要折入最后一行）预留核心胶囊空间，绝不被可选段挤掉。
	trailingEssentialW := make([]int, len(segs)+1)
	for i := len(segs) - 1; i >= 0; i-- {
		trailingEssentialW[i] = trailingEssentialW[i+1]
		if segs[i].essential && pillWidths[i] > 0 {
			trailingEssentialW[i] += sepW + pillWidths[i]
		}
	}

	shrinkPath := func(s rawSeg, avail int) (string, int) {
		if !s.isPath || avail < 10 {
			return "", 0
		}
		p := renderPillFitted(s.text, avail, true, s.style, pal)
		if pw := ansi.StringWidth(p); p != "" && pw <= avail {
			return p, pw
		}
		return "", 0
	}

	var lines []string
	cur := ""
	curW := 0
	for i, s := range segs {
		pill := renderedPills[i]
		pw := pillWidths[i]
		if pill == "" {
			continue
		}
		onLastLine := len(lines)+1 >= maxLines
		reserveAfter := trailingEssentialW[i+1]

		if cur == "" {
			// 即使当前最后一行尚为空，放置可选段前也必须扣减后续核心胶囊预留总宽。
			if onLastLine && !s.essential && reserveAfter > 0 && pw+reserveAfter > width {
				if shrunk, sw := shrinkPath(s, width-reserveAfter); shrunk != "" {
					cur, curW = shrunk, sw
				}
				continue
			}
			cur, curW = pill, pw
			continue
		}

		if onLastLine && !s.essential && reserveAfter > 0 && curW+sepW+pw+reserveAfter > width {
			if shrunk, sw := shrinkPath(s, width-curW-sepW-reserveAfter); shrunk != "" {
				cur += sep + shrunk
				curW += sepW + sw
			}
			continue
		}
		if curW+sepW+pw <= width {
			cur += sep + pill
			curW += sepW + pw
			continue
		}
		if !onLastLine {
			// 可选段准备折入最后一行时，同样先检查是否会挤掉后续核心段；放不下则跳过不提前换行。
			if len(lines)+2 >= maxLines && !s.essential && reserveAfter > 0 && pw+reserveAfter > width {
				if shrunk, sw := shrinkPath(s, width-reserveAfter); shrunk != "" {
					lines = append(lines, cur)
					cur, curW = shrunk, sw
				}
				continue
			}
			lines = append(lines, cur)
			cur, curW = pill, pw
			continue
		}
		if shrunk, sw := shrinkPath(s, width-curW-sepW); shrunk != "" {
			cur += sep + shrunk
			curW += sepW + sw
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	for i, l := range lines {
		if ansi.StringWidth(l) > width {
			lines[i] = FitWidth(l, width)
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) renderInitBanner() string {
	maxLines := 2
	if m.height < 12 {
		maxLines = 1
	}
	ws := m.cfg.Workspace
	if ws.DisplayDir == "" && m.cfg.WorkDir != "" {
		ws.DisplayDir = SanitizeInline(m.cfg.WorkDir)
	}
	return RenderStartupBanner(StartupBannerData{
		ProviderName: m.cfg.ProviderName,
		ModelName:    m.cfg.ModelName,
		Effort:       m.currentEffort(),
		Mode:         string(m.currentMode()),
		Workspace:    ws,
	}, m.width, maxLines, m.pal)
}

// renderBottomBar 渲染严格单行的 Starship 底部状态色带（不含 zh/en 语言标记）：
// 状态指示 + 模型胶囊 + effort 胶囊（非 off）+ 权限模式胶囊 + 紧凑 Git 分支（>=92）+ token 用量（>=72）+ 按键提示。
// 40 列窄屏下优先保证状态与权限模式完整可见，优雅省略次要段，严守 ansi.StringWidth(line) <= m.width。
func (m *Model) renderBottomBar() string {
	var badge, label, hint string
	switch {
	case m.focus == focusApproval && m.approval != nil:
		badge = m.pal.Warn.Render("▸")
		label = m.msg.StatusWaitingPerm
		if len(m.pendingPrompts) > 0 {
			label = fmt.Sprintf("%s (+%d)", label, len(m.pendingPrompts))
		}
		hint = m.approval.keyHint(m.msg)
	case m.running || m.hookBusy:
		badge = m.pal.Warn.Render(m.spinner.View())
		label = m.statusText()
		switch {
		case m.effortPickerVisible():
			hint = m.msg.KeyHintEffortSlider
		case m.optionPickerVisible():
			hint = m.msg.KeyHintOptionPicker
		case m.atPickerVisible():
			hint = m.msg.KeyHintAtPicker
		default:
			hint = m.msg.KeyHintBusy
		}
	default:
		badge = m.pal.OK.Render("●")
		label = m.msg.StatusReady
		switch {
		case m.effortPickerVisible():
			hint = m.msg.KeyHintEffortSlider
		case m.optionPickerVisible():
			hint = m.msg.KeyHintOptionPicker
		case m.atPickerVisible() || m.slashSuggestionsVisible():
			hint = m.msg.KeyHintAtPicker
		default:
			hint = m.msg.KeyHintIdle
		}
	}

	statusSeg := badge + " " + label
	if m.pal.Plain {
		statusSeg = ansi.Strip(badge) + " " + label
	} else {
		statusSeg = badge + " " + m.pal.Bold.Render(label)
	}

	modeStr := string(m.currentMode())
	modeSeg := renderPill(modeStr, m.pal.ModePill(modeStr), m.pal)

	sep := " "
	if m.pal.Plain {
		sep = " · "
	}
	sepW := ansi.StringWidth(sep)

	width := m.width
	if width <= 0 {
		width = 80
	}

	// 1) 必选核心：状态指示 + 权限模式胶囊（在 40 列下也必须完整呈现）。
	usedW := ansi.StringWidth(statusSeg)
	hasMode := false
	if modeSeg != "" && usedW+sepW+ansi.StringWidth(modeSeg) <= width {
		usedW += sepW + ansi.StringWidth(modeSeg)
		hasMode = true
	}

	// 2) 按优先级尝试加入次要胶囊，严格校验总宽不超 m.width。
	var modelSeg, effortSeg, gitSeg, tokSeg, hintSeg string
	tryReserve := func(seg string) bool {
		if seg == "" {
			return false
		}
		sw := ansi.StringWidth(seg)
		if usedW+sepW+sw > width {
			return false
		}
		usedW += sepW + sw
		return true
	}

	if width >= 60 {
		if rawModel := strings.TrimSpace(SanitizeInline(m.cfg.ModelName)); rawModel != "" {
			modelLabel := rawModel
			modelCap := 24
			if width >= 108 {
				modelLabel = formatModelBadge(m.cfg.ProviderName, rawModel)
				modelCap = 34
			}
			cand := renderPillFitted(modelLabel, modelCap, false, m.pal.PillModel, m.pal)
			if tryReserve(cand) {
				modelSeg = cand
			}
		}
	}
	// 非 off 的思考强度即使在 40 列窄屏也保留紧凑标记（◆high），优先于次要按键提示（P1-2）。
	if eff := m.currentEffort(); eff != "" && eff != "off" {
		effLabel := "◆ " + eff
		if width < 60 {
			effLabel = "◆" + eff
		}
		cand := renderPill(effLabel, m.pal.PillEffort, m.pal)
		if tryReserve(cand) {
			effortSeg = cand
		}
	}

	if width >= 92 {
		if gitText, dirty := formatGitBadge(m.cfg.Workspace, true); gitText != "" {
			st := m.pal.PillGitClean
			if dirty {
				st = m.pal.PillGitDirty
			}
			cand := renderPillFitted(gitText, 22, false, st, m.pal)
			if tryReserve(cand) {
				gitSeg = cand
			}
		}
	}

	if width >= 72 && (m.turnUsage.Input > 0 || m.turnUsage.Output > 0) {
		tokPlain := fmt.Sprintf("%d/%d tok", m.turnUsage.Input, m.turnUsage.Output)
		cand := tokPlain
		if !m.pal.Plain {
			cand = m.pal.Muted.Render(tokPlain)
		}
		if tryReserve(cand) {
			tokSeg = cand
		}
	}

	if hint != "" {
		// 末列预留 1 列余量：既避免终端 pending-wrap，又保障 cursorSyncFlip 尾随空格在 Ascii 下可翻转。
		remain := width - usedW - sepW - 1
		if remain >= 12 {
			h := FitWidth(SanitizeInline(hint), remain)
			if m.pal.Plain {
				hintSeg = h
			} else {
				hintSeg = m.pal.Muted.Render(h)
			}
		}
	}

	// 3) 按规范视觉顺序拼装：状态 → 模型 → effort → 模式 → Git → token → 按键提示。
	parts := make([]string, 0, 7)
	parts = append(parts, statusSeg)
	if modelSeg != "" {
		parts = append(parts, modelSeg)
	}
	if effortSeg != "" {
		parts = append(parts, effortSeg)
	}
	if hasMode {
		parts = append(parts, modeSeg)
	}
	if gitSeg != "" {
		parts = append(parts, gitSeg)
	}
	if tokSeg != "" {
		parts = append(parts, tokSeg)
	}
	if hintSeg != "" {
		parts = append(parts, hintSeg)
	}

	line := strings.Join(parts, sep)
	if ansi.StringWidth(line) > width {
		return FitWidth(line, width)
	}
	return line
}
