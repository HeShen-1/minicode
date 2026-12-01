// 全屏查看器(#33):/status 与 /usage 的 tab 式面板。进 alternate screen
// (ESC[?1049h)渲染,退出还原——面板内容不进 scrollback、不留终端
// (用户反馈:「查看才显示,退出之后不要显示」)。不引 bubbletea:
// 就是「切屏 → 全量重画 → 读方向键切 tab → q/Esc 退出还原」。
//
// 分层:renderViewer 纯函数(tabs + 激活页 + 滚动 → 一屏文本),
// 测试不需要终端;runViewer 有状态壳(alt-screen 进出、事件循环、
// 每 tab 的滚动偏移)。输入路由:lineSource.BeginOverlay 后 dispatch
// 把全部事件转发给查看器,编辑缓冲与框暂停;退出时 EndOverlay 清缓冲。
package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

// sessionRec 用量页的数据源(sessions.SessionStat 的别名,#33)。
type sessionRec = sessions.SessionStat

// aggregateRecs 窗口聚合的薄封装(viewer 页共用)。
func aggregateRecs(recs []sessionRec, days int) sessions.Stats {
	return sessions.Aggregate(recs, time.Now(), days)
}

// viewTab 一个 tab:名字 + 一屏内容(纯文本行,渲染层统一上色)。
type viewTab struct {
	Name  string
	Lines []string
}

// renderViewer 渲染一屏:tab 栏(激活反色)+ 内容窗口(按 offset 滚动)+
// 底部键位行。width/height 是可用画布;内容行超窗截断,滚动由调用方算。
func renderViewer(tabs []viewTab, active, offset, width, height int) string {
	return renderViewerWithTheme(currentViewerTheme(), tabs, active, offset, width, height)
}

// currentViewerTheme 在宿主边界快照遗留主题,让 diff 外框和内容共享同一份值(#97)。
func currentViewerTheme() theme.Theme { return statusTheme }

func renderViewerWithTheme(th theme.Theme, tabs []viewTab, active, offset, width, height int) string {
	if width < 20 {
		width = 20
	}
	if height < 6 {
		height = 6
	}
	base := lipgloss.NewStyle()
	dim := base.Foreground(lipgloss.Color(th.Colors.Dim))
	faint := base.Foreground(lipgloss.Color(th.Colors.Faint))

	// v2:激活 tab 在反色之上叠 Accent 前景(plain 空色,字节不变)。
	activeTab := lipgloss.NewStyle().Reverse(true)
	if th.Colors.Accent != "" {
		activeTab = activeTab.Foreground(lipgloss.Color(th.Colors.Accent))
	}
	var bar []string
	for i, t := range tabs {
		label := " " + t.Name + " "
		if i == active {
			bar = append(bar, activeTab.Render(label))
			continue
		}
		bar = append(bar, dim.Render(label))
	}
	sep := faint.Render("│")

	body := tabs[active].Lines
	vis := height - 3 // tab 栏 + 空行 + 键位行
	if vis < 1 {
		vis = 1
	}
	if offset > len(body)-1 {
		offset = len(body) - 1
	}
	if offset < 0 {
		offset = 0
	}
	end := offset + vis
	if end > len(body) {
		end = len(body)
	}
	rows := []string{strings.Join(bar, sep), ""}
	for _, l := range body[offset:end] {
		rows = append(rows, tui.FitHeadANSI(l, width)) // SGR 不占宽(#42 主题令牌行)
	}
	for len(rows) < vis+2 {
		rows = append(rows, "")
	}
	// v2 键位图例:按键用主题键位色,说明文字仍是暗级;plain 空色 → 原文本。
	keycap := lipgloss.NewStyle()
	if th.MenuKeycapColor != "" {
		keycap = keycap.Foreground(lipgloss.Color(th.MenuKeycapColor))
	}
	legend := keycap.Render("←→") + faint.Render(" 切换 · ") +
		keycap.Render("↑↓") + faint.Render(" 滚动 · ") +
		keycap.Render("q/Esc/⏎") + faint.Render(" 退出")
	rows = append(rows, legend)
	return strings.Join(rows, "\n")
}

// viewerFrame 一屏的终端序列:清屏归位 + 内容(逐行,避免行尾 \n 触发滚动)。
// 进出 alt-screen 由 screen.BeginFullscreen/EndFullscreen 负责(#37 同一出口),
// 这里不再自写 ?1049h。
func viewerFrame(screen string) string {
	var b strings.Builder
	b.WriteString("\x1b[H\x1b[2J")
	for i, ln := range strings.Split(screen, "\n") {
		if i > 0 {
			b.WriteString("\x1b[E") // CNL:下一行行首,最后一行之后不再下移
		}
		b.WriteString("\r\x1b[2K")
		b.WriteString(ln)
	}
	return b.String()
}

// runViewer 查看器主循环:返回用户是否切过 tab(暂不消费)。
// 事件:←→/Tab 切页,↑↓ 滚动,q/Esc/Enter 退出;其余忽略。
// 进出全屏走 screen.BeginFullscreen/EndFullscreen(#37):REPL 在 alt 就复用
// 同一个 alt-screen(EndFullscreen 后由 resumeViewer 重画 REPL),在
// line-mode 就临时进 alt、退出还原——两种起点都成对、可逆。
func runViewer(s *screen, src *lineSource, tabs []viewTab, initial int) {
	events := src.BeginOverlay()
	defer src.EndOverlay()
	out := s.writer()
	s.BeginFullscreen()
	defer s.EndFullscreen()

	active := initial
	if active < 0 || active >= len(tabs) {
		active = 0
	}
	offsets := make([]int, len(tabs))
	draw := func() {
		s.BeginFrame() // 全屏重绘帧同步(#37);流式正文不裹
		defer s.EndFrame()
		w, h := src.Width(), src.Height()
		fmt.Fprint(out, viewerFrame(renderViewer(tabs, active, offsets[active], w, h)))
	}
	draw()
	for ev := range events {
		switch ev.Kind {
		case evRight, evTab:
			active = (active + 1) % len(tabs)
			draw()
		case evLeft:
			active = (active - 1 + len(tabs)) % len(tabs)
			draw()
		case evUp:
			if offsets[active] > 0 {
				offsets[active]--
				draw()
			}
		case evDown:
			offsets[active]++
			draw()
		case evPageUp, evPageDown: // #42:整页滚动(PgUp/PgDn)
			page := max(1, src.Height()-4)
			if ev.Kind == evPageUp {
				offsets[active] -= page
				if offsets[active] < 0 {
					offsets[active] = 0
				}
			} else {
				offsets[active] += page
			}
			draw()
		case evWheel: // 滚轮:按格滚行,上翻不出顶
			offsets[active] += ev.Lines
			if offsets[active] < 0 {
				offsets[active] = 0
			}
			draw()
		case evEsc, evEOF, evCtrlC: // #41:Ctrl-C 在查看器里 = 取消当前层(退出查看器)
			return
		case evLine:
			return // ⏎ = 退出
		case evEcho:
			if ev.Text == "q" || ev.Text == "Q" {
				return
			}
		}
	}
}

// runKeyPanel ? 快捷键面板(#42):复用 runViewer 的 overlay 路由与全屏进出,
// 内容是键位表按 Kind 分组的单页视图;Esc/q/⏎ 退出后由调用方 resumeViewer 重画。
func runKeyPanel(s *screen, src *lineSource) {
	runViewer(s, src, []viewTab{{Name: "快捷键", Lines: keyPanelLines()}}, 0)
}

// ===== 数据页组装(#33:/status 图 21、/usage 图 22、overview 图 23、models 图 24)=====

// cacheLine 缓存命中/写入展示行(#39):两者都无则留空;命中率以最近一轮
// prompt 为分母,分母为 0 时记 0%,绝不除零。
func cacheLine(row func(string, string) string, cacheRead, cacheCreation, prompt int) string {
	if cacheRead == 0 && cacheCreation == 0 {
		return ""
	}
	rate := 0
	if prompt > 0 {
		rate = cacheRead * 100 / prompt
	}
	return row("cache", fmt.Sprintf("read %s · write %s · 命中 %d%%", comma(cacheRead), comma(cacheCreation), rate))
}

// statusTabLines 运行状态页:版本/模型/目录/档位/主题/用量快照(图 21 版式)。
func statusTabLines(info theme.BannerInfo, s statusbar.State, themeName string) []string {
	base := lipgloss.NewStyle()
	acc := base.Foreground(lipgloss.Color(statusTheme.Colors.Accent))
	dim := base.Foreground(lipgloss.Color(statusTheme.Colors.Dim))
	row := func(k, v string) string { return dim.Render("  "+k+"  ") + v }
	return []string{
		"",
		acc.Render("  minicode v" + info.Version),
		"",
		row("模型", info.Model),
		row("provider", info.Provider),
		row("目录", info.DirShort),
		row("git", s.GitBranch),
		row("档位", string(s.Mode)+"(Shift+Tab 切换)"),
		row("主题", themeName+"(/theme 切换)"),
		"",
		row("effort", coloredEffort(s.Effort)+"(/effort 切换)"),
		row("tokens", fmt.Sprintf("in %s · out %s(会话累计)", comma(s.TokensIn), comma(s.TokensOut))),
		row("turn", statusbar.TurnValue(s.Turn, s.MaxTurns)),
		cacheLine(row, s.CacheRead, s.CacheCreation, s.CtxUsed),
		"",
		dim.Render("  会话文件在 " + info.Dir),
	}
}

// usageTabLines 用量页(图 22):近 N 天汇总 + 按天条形 + 按模型行。
func usageTabLines(recs []sessionRec, days int) []string {
	base := lipgloss.NewStyle()
	acc := base.Foreground(lipgloss.Color(statusTheme.Colors.Accent))
	dim := base.Foreground(lipgloss.Color(statusTheme.Colors.Dim))
	faint := base.Foreground(lipgloss.Color(statusTheme.Colors.Faint))
	st := aggregateRecs(recs, days)
	lines := []string{"", acc.Render(fmt.Sprintf("  近 %d 天 · %d 场", days, st.Sessions))}
	lines = append(lines, dim.Render(fmt.Sprintf("  in %s · out %s", comma(st.Input), comma(st.Output))))
	if st.CacheRead > 0 || st.CacheCreation > 0 {
		rate := 0
		if st.Input > 0 {
			rate = st.CacheRead * 100 / st.Input
		}
		lines = append(lines, dim.Render(fmt.Sprintf("  cache read %s · write %s · 命中 %d%%",
			comma(st.CacheRead), comma(st.CacheCreation), rate)))
	}
	maxIn := 1
	for _, d := range st.Days {
		if d.Input > maxIn {
			maxIn = d.Input
		}
	}
	for _, d := range st.Days {
		w := d.Input * 14 / maxIn
		if w == 0 && d.Input > 0 {
			w = 1
		}
		lines = append(lines, fmt.Sprintf("  %s %s %s in · %s out · %d 场",
			dim.Render(d.Date.Format("01-02")),
			acc.Render(strings.Repeat("█", w)), comma(d.Input), comma(d.Output), d.Sessions))
	}
	if ms := modelAgg(recs); len(ms) > 0 {
		lines = append(lines, "", faint.Render("  按模型"))
		for _, m := range ms {
			lines = append(lines, fmt.Sprintf("  %s  %s in · %s out · %d 场",
				m.Model, comma(m.In), comma(m.Out), m.Sessions))
		}
	}
	return lines
}

// overviewTabLines 总览页(图 23):按天表格全列 + 合计。
func overviewTabLines(recs []sessionRec, days int) []string {
	base := lipgloss.NewStyle()
	dim := base.Foreground(lipgloss.Color(statusTheme.Colors.Dim))
	faint := base.Foreground(lipgloss.Color(statusTheme.Colors.Faint))
	st := aggregateRecs(recs, days)
	hasCache := st.CacheRead > 0 || st.CacheCreation > 0
	header := "  日期          场次      in        out"
	if hasCache {
		header += "     cache r/w"
	}
	lines := []string{"", faint.Render(header),
		dim.Render("  ─────────────────────────────────────")}
	for _, d := range st.Days {
		line := fmt.Sprintf("  %s      %3d   %8s   %8s",
			d.Date.Format("2006-01-02"), d.Sessions, comma(d.Input), comma(d.Output))
		if hasCache {
			line += fmt.Sprintf("   %s/%s", comma(d.CacheRead), comma(d.CacheCreation))
		}
		lines = append(lines, line)
	}
	total := fmt.Sprintf("  合计          %3d   %8s   %8s", st.Sessions, comma(st.Input), comma(st.Output))
	if hasCache {
		total += fmt.Sprintf("   %s/%s", comma(st.CacheRead), comma(st.CacheCreation))
	}
	lines = append(lines, dim.Render("  ─────────────────────────────────────"), total)
	return lines
}

// modelAgg 按模型聚合(图 24 models 页数据源):in 降序。
type modelRow struct {
	Model    string
	Sessions int
	In, Out  int
}

func modelAgg(recs []sessionRec) []modelRow {
	by := map[string]*modelRow{}
	for _, r := range recs {
		m := r.Model
		if m == "" {
			m = "(未知)"
		}
		row, ok := by[m]
		if !ok {
			row = &modelRow{Model: m}
			by[m] = row
		}
		row.Sessions++
		row.In += r.Input
		row.Out += r.Output
	}
	rows := make([]modelRow, 0, len(by))
	for _, v := range by {
		rows = append(rows, *v)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].In > rows[j].In })
	return rows
}

// modelsTabLines models 页(图 24):按模型聚合 + 占比条。
func modelsTabLines(recs []sessionRec) []string {
	base := lipgloss.NewStyle()
	acc := base.Foreground(lipgloss.Color(statusTheme.Colors.Accent))
	dim := base.Foreground(lipgloss.Color(statusTheme.Colors.Dim))
	faint := base.Foreground(lipgloss.Color(statusTheme.Colors.Faint))
	ms := modelAgg(recs)
	if len(ms) == 0 {
		return []string{"", dim.Render("  还没有会话数据")}
	}
	total := 0
	for _, m := range ms {
		total += m.In + m.Out
	}
	lines := []string{"", faint.Render("  模型                    会话      in        out     占比")}
	maxIn := 1
	for _, m := range ms {
		if m.In > maxIn {
			maxIn = m.In
		}
	}
	for _, m := range ms {
		pct := 0
		if total > 0 {
			pct = (m.In + m.Out) * 100 / total
		}
		w := m.In * 12 / maxIn
		lines = append(lines, fmt.Sprintf("  %-22s %3d  %9s  %9s  %3d%% %s",
			m.Model, m.Sessions, comma(m.In), comma(m.Out), pct, acc.Render(strings.Repeat("█", w))))
	}
	return lines
}

// effortLabel 档位显示:空 = off。
func effortLabel(l string) string {
	if l == "" {
		return "off"
	}
	return l
}

// coloredEffort 状态页的彩色档位(#33)。
func coloredEffort(l string) string {
	base := lipgloss.NewStyle()
	if c := statusbar.EffortColor(l); c != "" {
		return base.Foreground(lipgloss.Color(c)).Render(effortLabel(l))
	}
	return base.Render(effortLabel(l))
}
