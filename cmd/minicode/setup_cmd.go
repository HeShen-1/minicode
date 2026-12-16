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
			if !nonInteractive && !(setupTTY(in) && setupTTY(out)) {
				return usageError("minicode setup requires a TTY; use --non-interactive to supply answers on stdin")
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

// maybeFirstRunSetup is the entry point for a host with a line-oriented TTY.
func maybeFirstRunSetup(in io.Reader, out, errOut io.Writer, lang string) error {
	if !(setupTTY(in) && setupTTY(out)) {
		return nil
	}
	needs, err := config.NeedsFirstRunSetup()
	if err != nil || !needs {
		return err
	}
	_, err = runSetupWizard(in, out, errOut, lang, true)
	return err
}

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
	terminal, _ := in.(interface{ Fd() uintptr })
	isTTY := setupTTY(in)
	// 终端和管道可能正在等待一整行。取消读取，但保留原始输入供宿主继续使用。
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
	read := func(prompt string, hideInput bool) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if hideInput && isTTY {
			return readSetupKeyName(lines, out, terminal.Fd(), prompt)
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
		choice, err := read(tr("Provider: ", "供应商："), false)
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
			prompt += " [" + fallback + "]"
		}
		hideInput := field.name == "api_key_env"
		if hideInput && isTTY {
			prompt += tr(" (input hidden)", "（输入不回显）")
		}
		for {
			value, err := read(prompt+tr(": ", "："), hideInput)
			if err != nil {
				return false, err
			}
			if value == "" {
				value = fallback
			}
			*field.value = value
			// 未填写的后续字段由它们各自的提示处理。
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
		confirm, err := read(fmt.Sprintf(prompt, path), false)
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
	fmt.Fprintf(out, tr("Saved configuration to %q.\n", "配置已保存到 %q。\n"), path)
	keyEnv := input.APIKeyEnv
	if keyEnv == "" {
		preset, _ := config.FindPreset(input.ProviderName)
		keyEnv = preset.APIKeyEnv
	}
	if keyEnv != "" && os.Getenv(keyEnv) == "" {
		fmt.Fprintln(out, tr("Set your key in the shell before running minicode:", "运行 minicode 前，请在 shell 中设置密钥："))
		fmt.Fprintf(out, "  export %s=\"...\"\n", keyEnv)
	} else {
		fmt.Fprintln(out, tr("Run: minicode", "运行：minicode"))
	}
	return true, nil
}

// 保留待取消的读取路径，并在密钥变量名阶段关闭终端回显，避免误粘贴的密钥进入终端记录。
func readSetupKeyName(in *bufio.Reader, out io.Writer, fd uintptr, prompt string) (_ string, err error) {
	state, err := term.MakeRaw(fd)
	if err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, term.Restore(fd, state))
		_, _ = fmt.Fprintln(out)
	}()
	if _, err := io.WriteString(out, prompt); err != nil {
		return "", err
	}
	var name []byte
	for {
		b, err := in.ReadByte()
		if err != nil {
			return "", err
		}
		switch b {
		case '\r', '\n':
			return strings.TrimSpace(string(name)), nil
		case 3:
			return "", context.Canceled
		case 4:
			return "", io.EOF
		case 8, 127:
			if len(name) > 0 {
				name = name[:len(name)-1]
			}
		default:
			name = append(name, b)
		}
	}
}
