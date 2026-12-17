package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
)

func TestRenderStartupBannerLightDarkPlainAndWidthBounds(t *testing.T) {
	data := StartupBannerData{
		ProviderName: "anthropic",
		ModelName:    "glm-5.4",
		Effort:       "high",
		Mode:         "work",
		Workspace: WorkspaceMeta{
			DisplayDir: "~/work/Golang/minicode",
			GitBranch:  "main",
			GitDirty:   true,
			GitAhead:   3,
			GitBehind:  1,
			Toolchains: []ToolchainBadge{
				{Name: "go", Version: "1.27.0"},
				{Name: "node", Version: "v22.14.0"},
			},
		},
	}

	// 1) 宽屏 140 列（浅色 + 深色）：单行完整呈现 Starship 色带所有段。
	for _, isDark := range []bool{false, true} {
		pal := NewPalette(isDark)
		wide := RenderStartupBanner(data, 140, 2, pal)
		if strings.Contains(wide, "\n") {
			t.Fatalf("isDark=%v wide 140 banner should stay 1 line:\n%s", isDark, ansi.Strip(wide))
		}
		if cw := ansi.StringWidth(wide); cw > 140 {
			t.Fatalf("isDark=%v wide 140 exceeded width %d", isDark, cw)
		}
		plain := ansi.Strip(wide)
		for _, want := range []string{"minicode", "~/work/Golang/minicode", "⎇ main * ↑3 ↓1", "go 1.27.0", "node v22.14.0", "anthropic · glm-5.4", "◆ high", "work"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("isDark=%v wide banner missing %q: %q", isDark, want, plain)
			}
		}
	}

	// 2) 中窄屏（80 列、40 列）：最多 2 行，且每行严格 <= width。
	for _, tc := range []struct {
		w, maxLines int
	}{
		{80, 2},
		{40, 2},
		{40, 1},
		{24, 1},
	} {
		got := RenderStartupBanner(data, tc.w, tc.maxLines, NewPalette(false))
		lines := strings.Split(got, "\n")
		if len(lines) > tc.maxLines {
			t.Fatalf("w=%d maxLines=%d produced %d lines:\n%s", tc.w, tc.maxLines, len(lines), ansi.Strip(got))
		}
		for i, l := range lines {
			if cw := ansi.StringWidth(l); cw > tc.w {
				t.Errorf("w=%d maxLines=%d line %d width %d > %d: %q", tc.w, tc.maxLines, i, cw, tc.w, ansi.Strip(l))
			}
		}
	}

	// 3) 超长 ~/ 路径截断时保留 ~/ 前缀，方便一眼识别家目录相对路径。
	longPathBanner := RenderStartupBanner(StartupBannerData{
		ModelName: "glm-5.4",
		Mode:      "default",
		Workspace: WorkspaceMeta{DisplayDir: "~/very/deep/nested/workspace/minicode/m3-starship-effort-provider"},
	}, 120, 1, NewPalette(false))
	if !strings.Contains(ansi.Strip(longPathBanner), "~/…") {
		t.Fatalf("long home path should preserve ~/ prefix: %q", ansi.Strip(longPathBanner))
	}

	// 4) NO_COLOR / Ascii 纯文本退化：不含 ANSI 转义，以 · 连接各段。
	plainPal := NewPalette(false)
	plainPal.Plain = true
	plainBanner := RenderStartupBanner(data, 140, 2, plainPal)
	if strings.Contains(plainBanner, "\x1b") {
		t.Fatalf("Plain banner must not emit ANSI escapes: %q", plainBanner)
	}
	if !strings.Contains(plainBanner, "minicode · ~/work/Golang/minicode · ⎇ main * ↑3 ↓1") {
		t.Fatalf("Plain banner should join segments with ' · ': %q", plainBanner)
	}
}

func TestRenderStartupBannerSanitizesMaliciousGitAndDir(t *testing.T) {
	data := StartupBannerData{
		ProviderName: "anthropic\x1b[31m",
		ModelName:    "glm-5.4\nFAKE",
		Mode:         "default",
		Workspace: WorkspaceMeta{
			DisplayDir: "~/evil\x1b]52;c;ZGF0YQ==\x07dir",
			GitBranch:  "main\x1b[2J\u202ehijack\nline2",
			GitDirty:   true,
			Toolchains: []ToolchainBadge{{Name: "go", Version: "1.27\x1b[31m"}},
		},
	}
	raw := RenderStartupBanner(data, 140, 2, NewPalette(true))
	for _, forbidden := range []string{"\x1b]52", "\x1b[2J", "\x07", "\u202e"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("StartupBanner leaked untrusted sequence %q", forbidden)
		}
	}
	if strings.Contains(ansi.Strip(raw), "\n") {
		t.Fatalf("StartupBanner width 140 should remain single line after sanitizing embedded newlines: %q", ansi.Strip(raw))
	}
}

func TestBottomRibbonWideNarrowNoLangTagAndSanitization(t *testing.T) {
	m := newInteractTestModel(nil, HostHooks{}, nil)
	m.cfg.ProviderName = "anthropic"
	m.cfg.ModelName = "glm-5.4"
	m.cfg.Mode = permission.ModeWork
	m.cfg.Workspace = WorkspaceMeta{
		DisplayDir: "~/work/minicode",
		GitBranch:  "feat/\x1b[31minject\x07main",
		GitDirty:   true,
	}
	m.effort = "high"
	m.turnUsage = llm.Usage{Input: 1200, Output: 450}
	m.setLang(i18n.LangZH)

	// 1) 140 列宽屏：严格单行、<= 140、含状态 + 模型 + effort + 模式 + Git + token，且彻底不含 zh/en！
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
	bar140 := m.renderBottomBar()
	if strings.Contains(bar140, "\n") {
		t.Fatalf("bottom bar must be single line: %q", ansi.Strip(bar140))
	}
	if cw := ansi.StringWidth(bar140); cw > 140 {
		t.Fatalf("bottom bar width %d > 140: %q", cw, ansi.Strip(bar140))
	}
	for _, forbidden := range []string{"\x1b]52", "\x07"} {
		if strings.Contains(bar140, forbidden) {
			t.Fatalf("bottom bar leaked untrusted sequence %q", forbidden)
		}
	}
	plain140 := ansi.Strip(bar140)
	for _, want := range []string{"● 就绪", "anthropic · glm-5.4", "◆ high", "work", "⎇ feat/inject", "1200/450 tok"} {
		if !strings.Contains(plain140, want) {
			t.Fatalf("140-col bottom bar missing %q: %q", want, plain140)
		}
	}
	for _, tok := range strings.Fields(plain140) {
		if tok == "zh" || tok == "en" {
			t.Fatalf("bottom bar must not contain language tag %q: %q", tok, plain140)
		}
	}

	// 2) 40 列窄屏：严格单行 <= 40，保留状态、紧凑 effort（◆high）与权限模式，省略 token 等次要段，不含 zh/en（P1-2）。
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 8})
	bar40 := m.renderBottomBar()
	if strings.Contains(bar40, "\n") {
		t.Fatalf("40-col bottom bar wrapped: %q", ansi.Strip(bar40))
	}
	if cw := ansi.StringWidth(bar40); cw > 40 {
		t.Fatalf("40-col bottom bar width %d > 40: %q", cw, ansi.Strip(bar40))
	}
	plain40 := ansi.Strip(bar40)
	if !strings.Contains(plain40, "● 就绪") || !strings.Contains(plain40, "work") || !strings.Contains(plain40, "high") {
		t.Fatalf("40-col bottom bar must keep status, mode, and compact effort: %q", plain40)
	}
	if strings.Contains(plain40, "1200/450 tok") {
		t.Fatalf("40-col bottom bar should omit secondary token segment: %q", plain40)
	}
}

// TestStartupBannerLongPathPreservesModelAndMode 回归 P1-2 & Round 2：
// 160 字符超长目录路径 + 长 Git 分支 + 工具链在 40/60/80/100 列下均被安全裁剪/让位，
// 绝不挤掉模型名、effort 与权限模式，且每行宽度 <= width、总行数 <= maxLines。
func TestStartupBannerLongPathPreservesModelAndMode(t *testing.T) {
	longDir := "~/" + strings.Repeat("segment/", 19) + "minicode"
	data := StartupBannerData{
		ProviderName: "anthropic",
		ModelName:    "glm-5.4",
		Effort:       "high",
		Mode:         "work",
		Workspace: WorkspaceMeta{
			DisplayDir: longDir,
			GitBranch:  "HeShen-1/m3-starship-effort-provider",
			GitDirty:   true,
			GitAhead:   2,
			Toolchains: []ToolchainBadge{{Name: "go", Version: "1.27.0"}, {Name: "node", Version: "v22.14.0"}},
		},
	}
	for _, tc := range []struct {
		w, maxLines int
	}{
		{100, 2},
		{80, 2},
		{60, 2},
		{40, 2},
		{100, 1},
		{80, 1},
	} {
		got := RenderStartupBanner(data, tc.w, tc.maxLines, NewPalette(false))
		lines := strings.Split(got, "\n")
		if len(lines) > tc.maxLines {
			t.Fatalf("w=%d maxLines=%d exceeded lines (%d):\n%s", tc.w, tc.maxLines, len(lines), ansi.Strip(got))
		}
		for i, l := range lines {
			if cw := ansi.StringWidth(l); cw > tc.w {
				t.Errorf("w=%d maxLines=%d line %d width %d > %d: %q", tc.w, tc.maxLines, i, cw, tc.w, ansi.Strip(l))
			}
		}
		plain := ansi.Strip(got)
		for _, want := range []string{"minicode", "glm-5.4", "◆ high", "work"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("w=%d maxLines=%d long path/optional pills crowded out %q:\n%s", tc.w, tc.maxLines, want, plain)
			}
		}
	}
}

// TestTermDumbConsistentPlainDegradation 回归 P1-2：
// TERM=dumb（无 NO_COLOR）时，顶部启动色带与底部状态栏均采用同一套纯文本 · 分隔降级且零 ANSI 转义。
func TestTermDumbConsistentPlainDegradation(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")

	m := NewModel(Options{
		Runner:       stubRunner{},
		ProviderName: "anthropic",
		ModelName:    "glm-5.4",
		Effort:       "high",
		Mode:         permission.ModeWork,
		Workspace: WorkspaceMeta{
			DisplayDir: "~/work/minicode",
			GitBranch:  "main",
			Toolchains: []ToolchainBadge{{Name: "go", Version: "1.27.0"}},
		},
		InitialWidth:  120,
		InitialHeight: 24,
	}, nil)
	if !m.pal.Plain {
		t.Fatal("TERM=dumb should enable Palette.Plain")
	}
	banner := m.renderInitBanner()
	bar := m.renderBottomBar()
	if strings.Contains(banner, "\x1b") || strings.Contains(bar, "\x1b") {
		t.Fatalf("TERM=dumb leaked ANSI escapes: banner=%q bar=%q", banner, bar)
	}
	if !strings.Contains(banner, " · ") || !strings.Contains(bar, " · ") {
		t.Fatalf("TERM=dumb banner and bottom bar should both use ' · ' separator: banner=%q bar=%q", banner, bar)
	}
}
