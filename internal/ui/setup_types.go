package ui

import (
	"github.com/charmbracelet/colorprofile"

	"github.com/HeShen-1/minicode/internal/i18n"
)

// SetupProvider 描述向导展示的已探测供应商信息，与上层配置包解耦（绝不含密钥明文）。
type SetupProvider struct {
	Name      string
	Protocol  string
	BaseURL   string
	APIKeyEnv string
	Model     string
	Source    string // "global"、"project" 或 "env"
	EnvSet    bool
}

// SetupPreset 描述可供选择的内置预设或自定义模板项。
type SetupPreset struct {
	Name      string
	Protocol  string
	BaseURL   string
	APIKeyEnv string
	Model     string
	Custom    bool
}

// SetupDetected 汇总宿主探测到的已有供应商与已设置的环境变量名。
type SetupDetected struct {
	Providers  []SetupProvider
	EnvVarsSet []string
}

// SetupResult 是向导提交后返回给宿主的纯数据结果。
type SetupResult struct {
	ProviderName string
	Protocol     string
	BaseURL      string
	APIKeyEnv    string
	Model        string
	Language     string
}

// SetupValidationError 标识校验失败的表单字段，供向导定位焦点与本地化报错。
type SetupValidationError struct {
	Field   string
	Message string
}

func (e *SetupValidationError) Error() string { return e.Message }

// SetupOptions 配置 Bubble Tea v2 主屏交互式配置向导。
type SetupOptions struct {
	Lang          i18n.Lang
	AllowSkip     bool
	Detected      SetupDetected
	Presets       []SetupPreset
	Validate      func(SetupResult) error
	ConfigPath    string
	EnvCheck      func(name string) bool
	IsDark        bool
	QueryTheme    bool
	InitialWidth  int
	InitialHeight int
	ColorProfile  *colorprofile.Profile
}
