// ui.go — [ui] 段配置(评审 P1 拆分):config.go 早已超 800 行,AGENTS.md
// 明说「新配置优先进 internal/config/ 新文件而非继续长」,#40-#46 的八个
// 配置口应该落在这里,不再往主文件里堆。
package config

import (
	"fmt"
	"strings"
)

// uiSpec 是 [ui] 段(#33):终端外观杂项的配置口(配置即产品)。
type uiSpec struct {
	ContextWindow   int    `toml:"context_window"`       // 近似 ctx 窗口 tokens;0=未知,底栏不显示计量
	ResizeDebounce  int    `toml:"resize_debounce_ms"`   // 改窗重排的静默期毫秒;0=默认 50
	ExitGuardMs     int    `toml:"exit_guard_ms"`        // #41:两段式 Ctrl-C 退出确认窗口毫秒;0=默认 2000
	PasteFoldMin    *int   `toml:"paste_fold_min_lines"` // #40:粘贴折叠阈值;nil=默认 5,显式 0=关闭
	InlineDiffLines *int   `toml:"inline_diff_lines"`    // #98:紧凑预览预算;nil=默认 6,显式 0=关闭
	ShowKeyHints    *bool  `toml:"show_key_hints"`       // #71:输入框底边框键位提示;nil/true=开
	AtAttachMax     int    `toml:"at_attach_max_bytes"`  // #44A:单附件上限;0=默认 32768,负数报错
	BangShell       *bool  `toml:"bang_shell"`           // #44B:! shell 模式;nil/true=开
	SetTitle        *bool  `toml:"set_title"`            // #46:OSC 0 终端标题;nil/true=开
	Bell            string `toml:"bell"`                 // #46:always|never;空=always
	Hyperlinks      *bool  `toml:"hyperlinks"`           // #46:OSC 8 文件链接;nil/true=开
	TaskProgress    *bool  `toml:"task_progress"`        // #49:子代理实时进度块;nil/true=开
	EscEscUndo      *bool  `toml:"esc_esc_undo"`         // #58:空闲空缓冲双 Esc 撤销;nil/true=开
	ThemeAuto       *bool  `toml:"theme_auto"`           // #56:未显式选主题时 OSC 11 探测亮暗;nil/true=开
	PasteImage      string `toml:"paste_image"`          // 图片粘贴:off|key|auto;空=auto(每次粘贴探一次剪贴板)

	CommandTailLines *int  `toml:"command_tail_lines"`
	GroupExploration *bool `toml:"group_exploration"`
}

// PasteImage* 是 [ui].paste_image 的三个档位。
const (
	PasteImageOff  = "off"  // 不读系统剪贴板(远程/SSH 或无剪贴板工具时选它)
	PasteImageKey  = "key"  // 只在按 paste_image 键(默认 Ctrl-V)时读
	PasteImageAuto = "auto" // 每次粘贴开始时顺带探一次剪贴板,有图就贴图
)

// DefaultPasteFoldMin 粘贴折叠默认行数(#40):配置缺省时的阈值。
const DefaultPasteFoldMin = 5

const DefaultInlineDiffLines = 6

// LoadUI 解析 [ui] 段(#33):无 toml/无段 → 零值(context_window=0 → 不显示);
// 负数显式报错,绝不静默吞。
func LoadUI() (UISpec, error) {
	fc, err := loadFile()
	if err != nil {
		return UISpec{}, err
	}
	if fc.UI.ContextWindow < 0 {
		return UISpec{}, fmt.Errorf("ui.context_window 不能为负( got %d)", fc.UI.ContextWindow)
	}
	if fc.UI.ResizeDebounce < 0 {
		return UISpec{}, fmt.Errorf("ui.resize_debounce_ms 不能为负( got %d)", fc.UI.ResizeDebounce)
	}
	if fc.UI.ExitGuardMs < 0 {
		return UISpec{}, fmt.Errorf("ui.exit_guard_ms 不能为负( got %d)", fc.UI.ExitGuardMs)
	}
	foldMin := DefaultPasteFoldMin
	if fc.UI.PasteFoldMin != nil {
		if *fc.UI.PasteFoldMin < 0 {
			return UISpec{}, fmt.Errorf("ui.paste_fold_min_lines 不能为负( got %d)", *fc.UI.PasteFoldMin)
		}
		foldMin = *fc.UI.PasteFoldMin
	}
	inlineDiffLines := DefaultInlineDiffLines
	if fc.UI.InlineDiffLines != nil {
		inlineDiffLines = *fc.UI.InlineDiffLines
		if inlineDiffLines != 0 && (inlineDiffLines < 4 || inlineDiffLines > 8) {
			return UISpec{}, fmt.Errorf("ui.inline_diff_lines 只能是 0 或 4..8 (got %d)", inlineDiffLines)
		}
	}
	commandTailLines := 4
	if fc.UI.CommandTailLines != nil {
		commandTailLines = *fc.UI.CommandTailLines
		if commandTailLines != 0 && (commandTailLines < 3 || commandTailLines > 5) {
			return UISpec{}, fmt.Errorf("ui.command_tail_lines 只能是 0 或 3..5 (got %d)", commandTailLines)
		}
	}
	showHints := true
	if fc.UI.ShowKeyHints != nil {
		showHints = *fc.UI.ShowKeyHints
	}
	atMax := fc.UI.AtAttachMax
	if atMax < 0 { // 评审修复:负值点名报错,与同段兄弟键一致,不静默回落
		return UISpec{}, fmt.Errorf("ui.at_attach_max_bytes 不能为负( got %d)", atMax)
	}
	if atMax == 0 {
		atMax = DefaultAtAttachMaxBytes
	}
	bangShell := true
	if fc.UI.BangShell != nil {
		bangShell = *fc.UI.BangShell
	}
	setTitle := true
	if fc.UI.SetTitle != nil {
		setTitle = *fc.UI.SetTitle
	}
	bell := fc.UI.Bell
	if bell == "" {
		bell = "always"
	}
	if bell != "always" && bell != "never" {
		return UISpec{}, fmt.Errorf("ui.bell 只能是 always|never( got %q)", bell)
	}
	hyperlinks := true
	if fc.UI.Hyperlinks != nil {
		hyperlinks = *fc.UI.Hyperlinks
	}
	taskProgress := true
	if fc.UI.TaskProgress != nil {
		taskProgress = *fc.UI.TaskProgress
	}
	escEscUndo := true
	if fc.UI.EscEscUndo != nil {
		escEscUndo = *fc.UI.EscEscUndo
	}
	themeAuto := true
	if fc.UI.ThemeAuto != nil {
		themeAuto = *fc.UI.ThemeAuto
	}
	pasteImage := strings.TrimSpace(strings.ToLower(fc.UI.PasteImage))
	if pasteImage == "" {
		pasteImage = PasteImageAuto
	}
	if pasteImage != PasteImageOff && pasteImage != PasteImageKey && pasteImage != PasteImageAuto {
		return UISpec{}, fmt.Errorf("ui.paste_image 只能是 off|key|auto( got %q)", fc.UI.PasteImage)
	}
	return UISpec{
		ContextWindow:   fc.UI.ContextWindow,
		ResizeDebounce:  fc.UI.ResizeDebounce,
		ExitGuardMs:     fc.UI.ExitGuardMs,
		PasteFoldMin:    foldMin,
		InlineDiffLines: inlineDiffLines,
		ShowKeyHints:    showHints,
		AtAttachMax:     atMax,
		BangShell:       bangShell,
		SetTitle:        setTitle,
		Bell:            bell,
		Hyperlinks:      hyperlinks,
		TaskProgress:    taskProgress,
		EscEscUndo:      escEscUndo,
		ThemeAuto:       themeAuto,
		PasteImage:      pasteImage,

		CommandTailLines: commandTailLines,
		GroupExploration: fc.UI.GroupExploration == nil || *fc.UI.GroupExploration,
	}, nil
}

// UISpec 是 LoadUI 的导出形态(PasteFoldMin 已解析:缺省=5,显式 0=关闭)。
type UISpec struct {
	ContextWindow   int
	ResizeDebounce  int
	ExitGuardMs     int
	PasteFoldMin    int
	InlineDiffLines int
	ShowKeyHints    bool // 输入框底边框键位提示(#71),默认开
	AtAttachMax     int
	BangShell       bool
	SetTitle        bool
	Bell            string
	Hyperlinks      bool
	TaskProgress    bool
	EscEscUndo      bool
	ThemeAuto       bool
	PasteImage      string // off|key|auto

	CommandTailLines int
	GroupExploration bool
}

// DefaultAtAttachMaxBytes 单附件默认上限(#44A)。
const DefaultAtAttachMaxBytes = 32768
