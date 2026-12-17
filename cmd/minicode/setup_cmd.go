package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/ui"
	"github.com/charmbracelet/x/term"
	"github.com/muesli/cancelreader"
	"github.com/spf13/cobra"
)

func newSetupCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Configure the global default model provider",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.NoArgs(cmd, args); err != nil {
				return cliError{2, err}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			lang, _ := cmd.Flags().GetString("lang")
			if lang != "en" && lang != "zh" {
				return usageError("--lang must be en or zh")
			}
			in, out := cmd.InOrStdin(), cmd.OutOrStdout()
			nonInteractive, _ := cmd.Flags().GetBool("non-interactive")
			isInteractive := !nonInteractive && setupTTY(in) && setupTTY(out)
			if !nonInteractive && !isInteractive {
				return usageError("minicode setup requires a TTY; use --non-interactive to supply answers on stdin")
			}
			if isInteractive {
				explicitLang := ""
				if cmd.Flags().Changed("lang") {
					explicitLang = lang
				}
				_, err := runInteractiveSetup(cmd.Context(), in, out, explicitLang, false)
				return err
			}
			_, err := runSetupWizard(in, out, cmd.ErrOrStderr(), lang, false)
			return err
		},
	}
	cmd.Flags().String("lang", "en", "Setup language: en|zh")
	cmd.Flags().Bool("non-interactive", false, "Read setup answers from stdin without requiring a TTY")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return cliError{2, err} })
	return cmd
}

func setupTTY(stream any) bool {
	f, ok := stream.(interface{ Fd() uintptr })
	return ok && term.IsTerminal(f.Fd())
}

// maybeFirstRunSetup 仅在实际终端中启动可跳过的交互式配置向导。
func maybeFirstRunSetup(in io.Reader, out, _ io.Writer, lang string) error {
	if !(setupTTY(in) && setupTTY(out)) {
		return nil
	}
	_, err := runInteractiveSetup(context.Background(), in, out, lang, true)
	return err
}

func runInteractiveSetup(parentCtx context.Context, in io.Reader, out io.Writer, lang string, allowSkip bool) (bool, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	path, err := config.GlobalConfigPath()
	if err != nil {
		return false, err
	}
	detected := config.DetectExistingSetup(config.BaseDir())
	if lang == "" {
		lang = detected.Language
	}
	if lang == "" {
		lang = "en"
	}
	if lang != "en" && lang != "zh" {
		return false, usageError("--lang must be en or zh")
	}

	ctx, stop := signal.NotifyContext(parentCtx, os.Interrupt)
	defer stop()

	res, ok, err := ui.RunSetup(ctx, in, out, ui.SetupOptions{
		Lang:       i18n.Lang(lang),
		AllowSkip:  allowSkip,
		Detected:   toUISetupDetected(detected),
		Presets:    toUISetupPresets(config.BuiltinPresets()),
		Validate:   validateUISetupResult,
		ConfigPath: path,
		QueryTheme: true,
	})
	if err != nil || !ok {
		return false, err
	}
	input := toConfigSetupInput(res)
	if err := config.WriteGlobalConfig(path, input); err != nil {
		return false, err
	}
	printSetupSavedSummary(out, path, input)
	return true, nil
}

// toUISetupDetected 将配置探测结果映射为 UI 层独立 DTO，保持 internal/ui 不直接依赖 internal/config。
func toUISetupDetected(detected config.DetectedSetup) ui.SetupDetected {
	providers := make([]ui.SetupProvider, len(detected.Providers))
	for i, p := range detected.Providers {
		providers[i] = ui.SetupProvider{
			Name:      p.Name,
			Protocol:  p.Protocol,
			BaseURL:   p.BaseURL,
			APIKeyEnv: p.APIKeyEnv,
			Model:     p.Model,
			Source:    p.Source,
			EnvSet:    p.EnvSet,
		}
	}
	return ui.SetupDetected{
		Providers:  providers,
		EnvVarsSet: append([]string(nil), detected.EnvVarsSet...),
	}
}

func toUISetupPresets(presets []config.PresetInfo) []ui.SetupPreset {
	out := make([]ui.SetupPreset, len(presets))
	for i, p := range presets {
		out[i] = ui.SetupPreset{
			Name:      p.Name,
			Protocol:  p.Protocol,
			BaseURL:   p.BaseURL,
			APIKeyEnv: p.APIKeyEnv,
			Model:     p.Model,
			Custom:    p.Custom,
		}
	}
	return out
}

func toConfigSetupInput(res ui.SetupResult) config.SetupInput {
	return config.SetupInput{
		ProviderName: res.ProviderName,
		Protocol:     res.Protocol,
		BaseURL:      res.BaseURL,
		APIKeyEnv:    res.APIKeyEnv,
		Model:        res.Model,
		Language:     res.Language,
	}
}

func validateUISetupResult(res ui.SetupResult) error {
	err := config.ValidateSetupInput(toConfigSetupInput(res))
	if err == nil {
		return nil
	}
	var invalid *config.SetupInputError
	if errors.As(err, &invalid) {
		return &ui.SetupValidationError{Field: invalid.Field, Message: invalid.Error()}
	}
	return err
}

// runSetupWizard 保留 --non-interactive 逐行 stdin 路径供脚本与非 TTY 自动化使用。
func runSetupWizard(in io.Reader, out, errOut io.Writer, lang string, allowSkip bool) (written bool, err error) {
	if lang == "" {
		lang = "en"
	}
	if lang != "en" && lang != "zh" {
		return false, usageError("--lang must be en or zh")
	}
	tr := func(en, zh string) string {
		if lang == "zh" {
			return zh
		}
		return en
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	isTTY := setupTTY(in)
	if input, ok := in.(*os.File); ok {
		if info, err := input.Stat(); err == nil && (isTTY || info.Mode()&os.ModeNamedPipe != 0) {
			reader, err := cancelreader.NewReader(input)
			if err != nil {
				return false, err
			}
			defer reader.Close()
			canceled := make(chan struct{})
			stopCancel := context.AfterFunc(ctx, func() {
				reader.Cancel()
				close(canceled)
			})
			defer func() {
				if !stopCancel() {
					<-canceled
				}
			}()
			in = reader
		}
	}
	defer func() {
		switch {
		case errors.Is(err, io.EOF), errors.Is(err, context.Canceled), errors.Is(err, cancelreader.ErrCanceled):
			err = nil
		}
	}()

	lines := bufio.NewReader(in)
	read := func(prompt string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if _, err := fmt.Fprint(out, prompt); err != nil {
			return "", err
		}
		line, err := lines.ReadString('\n')
		if strings.ContainsRune(line, '\x03') {
			return "", context.Canceled
		}
		return strings.TrimSpace(line), err
	}

	presets := config.BuiltinPresets()
	var menu strings.Builder
	fmt.Fprintln(&menu, tr("Choose a model provider", "选择模型供应商"))
	for i, p := range presets {
		label := p.Name
		switch p.Name {
		case "custom-openai":
			label = tr("custom OpenAI-compatible", "自定义 OpenAI 兼容供应商")
		case "custom-anthropic":
			label = tr("custom Anthropic-compatible", "自定义 Anthropic 兼容供应商")
		}
		fmt.Fprintf(&menu, "%d. %s\n", i+1, label)
	}
	if allowSkip {
		fmt.Fprintln(&menu, tr("s. Skip setup", "s. 跳过设置"))
	}
	if _, err := io.WriteString(out, menu.String()); err != nil {
		return false, err
	}

	var p config.PresetInfo
	for {
		choice, err := read(tr("Provider: ", "供应商："))
		if err != nil {
			return false, err
		}
		if allowSkip && strings.EqualFold(choice, "s") {
			return false, nil
		}
		if n, err := strconv.Atoi(choice); err == nil && n >= 1 && n <= len(presets) {
			p = presets[n-1]
			break
		}
		fmt.Fprintln(errOut, tr("Enter a provider number from the list.", "请输入列表中的供应商编号。"))
	}
	input := config.SetupInput{
		ProviderName: p.Name, Protocol: p.Protocol, BaseURL: p.BaseURL, Model: p.Model, APIKeyEnv: p.APIKeyEnv, Language: lang,
	}
	if p.Custom {
		input.ProviderName = ""
	}
	fields := []struct {
		name, label, invalidZH string
		value                  *string
	}{
		{"provider", tr("Provider alias", "供应商别名"), "别名只能包含英文字母、数字、下划线或连字符。", &input.ProviderName},
		{"base_url", tr("Base URL", "服务器地址"), "服务器地址必须是 HTTP(S) URL，且不能包含凭据、查询参数或片段。", &input.BaseURL},
		{"model", tr("Model", "模型"), "模型不能为空。", &input.Model},
		{"api_key_env", tr("API key ENV VAR NAME (e.g. OPENAI_API_KEY). Do not enter the actual secret key",
			"API 密钥环境变量名（例如 OPENAI_API_KEY）。请勿输入实际密钥"),
			"请输入合法的环境变量名，例如 OPENAI_API_KEY。TOML 只保存变量名，绝不保存明文密钥。", &input.APIKeyEnv},
		{"language", tr("Default UI language (en/zh)", "默认界面语言（en/zh）"), "界面语言必须是 en 或 zh。", &input.Language},
	}
	for _, field := range fields {
		if field.name == "provider" && !p.Custom {
			continue
		}
		fallback := *field.value
		prompt := field.label
		if fallback != "" {
			prompt += " [" + ui.SanitizeInline(fallback) + "]"
		}
		for {
			value, err := read(prompt + tr(": ", "："))
			if err != nil {
				return false, err
			}
			if value == "" {
				value = fallback
			}
			*field.value = value
			var invalid *config.SetupInputError
			if !errors.As(config.ValidateSetupInput(input), &invalid) || invalid.Field != field.name {
				break
			}
			fmt.Fprintln(errOut, tr(invalid.Error(), field.invalidZH))
		}
	}

	path, err := config.GlobalConfigPath()
	if err != nil {
		return false, err
	}
	if _, err := os.Lstat(path); err == nil {
		if allowSkip {
			return false, nil
		}
		prompt := tr("Replace existing config at %q? [y/N]: ", "替换已有配置 %q？[y/N]：")
		confirm, err := read(fmt.Sprintf(prompt, ui.SanitizeInline(path)))
		if err != nil || !strings.EqualFold(confirm, "y") {
			return false, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := config.WriteGlobalConfig(path, input); err != nil {
		return false, err
	}
	printSetupSavedSummary(out, path, input)
	return true, nil
}

func printSetupSavedSummary(out io.Writer, path string, input config.SetupInput) {
	tr := func(en, zh string) string {
		if input.Language == "zh" {
			return zh
		}
		return en
	}
	fmt.Fprintf(out, tr("Saved configuration to %q (%s / %s).\n", "配置已保存到 %q（%s / %s）。\n"),
		ui.SanitizeInline(path), ui.SanitizeInline(input.ProviderName), ui.SanitizeInline(input.Model))
	keyEnv := input.APIKeyEnv
	if keyEnv == "" {
		preset, _ := config.FindPreset(input.ProviderName)
		keyEnv = preset.APIKeyEnv
	}
	if keyEnv != "" && os.Getenv(keyEnv) == "" {
		fmt.Fprintln(out, tr("Set your key in the shell before running minicode:", "运行 minicode 前，请在 shell 中设置密钥："))
		fmt.Fprintf(out, "  export %s=\"...\"\n", ui.SanitizeInline(keyEnv))
	} else {
		fmt.Fprintln(out, tr("Run: minicode", "运行：minicode"))
	}
}
