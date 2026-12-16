package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/spf13/cobra"
)

type cliError struct {
	code int
	err  error
}

func (e cliError) Error() string { return e.err.Error() }

func cliExitCode(err error) int {
	var e cliError
	if errors.As(err, &e) {
		return e.code
	}
	return 1
}

func usageError(format string, args ...any) error {
	return cliError{2, fmt.Errorf(format, args...)}
}

func addPrintFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringArrayP("print", "p", nil, "Run one prompt. Use '-' to read all of stdin.")
	f.Bool("no-session", false, "Skip session and request capture files")
	f.String("model", "", "Model ID or configured provider alias")
	f.Int("max-turns", 0, "Limit model turns per prompt (0: unlimited)")
	f.Duration("timeout", 0, "Time limit for --print (e.g. 30s, 0: unlimited)")
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 || cmd.Flags().Changed("print") {
			return nil
		}
		return cliError{2, cobra.NoArgs(cmd, args)}
	}
	cmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		cmd.SilenceUsage = true
		return cliError{2, err}
	})
}

func runPrint(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	f := cmd.Flags()
	values, _ := f.GetStringArray("print")
	if len(values) != 1 || len(args) != 0 {
		return usageError("provide exactly one --print <prompt> or --print -, with no positional arguments")
	}
	if f.Changed("lang") {
		return usageError("--print conflicts with --lang")
	}
	resumeID, continueSession, disabled, err := sessionFlags(cmd)
	if err != nil {
		return err
	}
	if continueSession {
		resumeID = "latest"
	}
	overrides, err := runtimeOverrides(cmd)
	if err != nil {
		return err
	}
	timeout, _ := f.GetDuration("timeout")
	if timeout < 0 {
		return usageError("--timeout must be nonnegative")
	}

	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer stop()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	prompt := values[0]
	if prompt == "-" {
		var err error
		prompt, err = readPrintPrompt(ctx, cmd.InOrStdin())
		if err != nil {
			return printContextError(ctx, fmt.Errorf("read prompt from stdin: %w", err))
		}
	}
	if strings.TrimSpace(prompt) == "" {
		return usageError("--print requires a nonempty prompt")
	}
	cfg, err := loadCLIRuntime(cmd.ErrOrStderr(), config.BaseDir(), overrides)
	if err != nil {
		return printContextError(ctx, err)
	}
	if len(cfg.MCP.Servers) != 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), "MCP servers are unavailable in --print with the current cancellation interface")
	}
	model, err := runtimeModel(cfg)
	if err != nil {
		return printContextError(ctx, err)
	}
	history.SetLimits(cfg.Agent.ToolOutputMaxLines, cfg.Agent.ToolOutputMaxChars)
	root := ""
	if !disabled {
		root = sessions.Dir()
	}
	rec := sessions.New(root)
	defer rec.Close()
	engine := runner.New(cfg, model, rec)
	if resumeID != "" {
		if _, err := engine.Resume(resumeID); err != nil {
			return printContextError(ctx, cliError{2, err})
		}
	}
	result := engine.RunTurn(ctx, runner.TurnRequest{Prompt: prompt}, nil, func(event runner.Event) {
		if event.Kind == runner.EventStatus && event.Status != "running" {
			fmt.Fprintln(cmd.ErrOrStderr(), event.Status)
		}
	})
	switch result.Outcome {
	case runner.TurnOK:
		answer := result.Answer
		if !strings.HasSuffix(answer, "\n") {
			answer += "\n"
		}
		_, err := io.WriteString(cmd.OutOrStdout(), answer)
		return err
	case runner.TurnPermissionDenied:
		return cliError{3, result.Err}
	case runner.TurnBudgetExceeded:
		return cliError{4, result.Err}
	case runner.TurnInterrupted:
		return cliError{130, result.Err}
	default:
		return result.Err
	}
}

func sessionFlags(cmd *cobra.Command) (resumeID string, latest, disabled bool, err error) {
	f := cmd.Flags()
	resumeID, _ = f.GetString("resume")
	latest, _ = f.GetBool("continue")
	disabled, _ = f.GetBool("no-session")
	switch {
	case f.Changed("resume") && (strings.TrimSpace(resumeID) == "" || latest):
		err = usageError("choose either --resume <session-id> or --continue")
	case disabled && (resumeID != "" || latest):
		err = usageError("--no-session conflicts with --resume and --continue")
	}
	return
}

func runtimeOverrides(cmd *cobra.Command) (config.RuntimeOverrides, error) {
	f := cmd.Flags()
	var overrides config.RuntimeOverrides
	if f.Changed("mode") {
		overrides.Mode, _ = f.GetString("mode")
		if _, err := permission.ParseMode(overrides.Mode); err != nil {
			return overrides, cliError{2, err}
		}
	}
	if f.Changed("model") {
		overrides.Model, _ = f.GetString("model")
		if strings.TrimSpace(overrides.Model) == "" {
			return overrides, usageError("--model requires a model ID or alias")
		}
	}
	if f.Changed("max-turns") {
		maxTurns, _ := f.GetInt("max-turns")
		if maxTurns < 0 {
			return overrides, usageError("--max-turns must be nonnegative")
		}
		overrides.MaxTurns = &maxTurns
	}
	return overrides, nil
}

func loadCLIRuntime(stderr io.Writer, base string, overrides config.RuntimeOverrides) (config.RuntimeConfig, error) {
	cfg, err := config.LoadRuntime(base, overrides)
	untrustedWarned := false
	for _, warning := range cfg.Warnings {
		fmt.Fprintln(stderr, warning)
		if strings.HasPrefix(warning, "untrusted project:") {
			untrustedWarned = true
		}
	}
	if untrustedWarned {
		fmt.Fprintln(stderr, `hint: run "minicode trust" to trust this project`)
	}
	return cfg, err
}

func checkProviderAuth(sel config.Selection) error {
	if sel.APIKeyEnv != "" {
		if os.Getenv(sel.APIKeyEnv) == "" {
			return fmt.Errorf("missing API key for provider %q (model %q): set %s in your environment or configure [provider.%s] in ~/.config/minicode/config.toml",
				sel.Name, sel.Model, sel.APIKeyEnv, sel.Name)
		}
		return nil
	}
	if sel.Protocol == "anthropic" && os.Getenv("ANTHROPIC_API_KEY") == "" && os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		return fmt.Errorf("missing API key for provider %q (model %q): set ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN in your environment, or configure a provider in ~/.config/minicode/config.toml",
			sel.Name, sel.Model)
	}
	return nil
}

func runtimeModel(cfg config.RuntimeConfig) (llm.LanguageModel, error) {
	sel := cfg.Selection
	if err := checkProviderAuth(sel); err != nil {
		return nil, err
	}
	if sel.Protocol == "anthropic" && sel.APIKeyEnv != "" && sel.APIKeyEnv != "ANTHROPIC_API_KEY" {
		// 旧 provider 工厂由 SDK 读取标准变量；只在独立 CLI 构造时临时映射。
		old, existed := os.LookupEnv("ANTHROPIC_API_KEY")
		if err := os.Setenv("ANTHROPIC_API_KEY", os.Getenv(sel.APIKeyEnv)); err != nil {
			return nil, err
		}
		defer func() {
			if existed {
				_ = os.Setenv("ANTHROPIC_API_KEY", old)
			} else {
				_ = os.Unsetenv("ANTHROPIC_API_KEY")
			}
		}()
	}
	return llm.NewProvider(sel.Protocol, sel.Model, sel.BaseURL, sel.APIKeyEnv, llm.WithRetries(cfg.Agent.APIRetries))
}

func readPrintPrompt(ctx context.Context, r io.Reader) (string, error) {
	type readResult struct {
		text string
		err  error
	}
	done := make(chan readResult, 1)
	go func() {
		prompt, err := io.ReadAll(r)
		done <- readResult{string(prompt), err}
	}()
	select {
	case result := <-done:
		return result.text, result.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func printContextError(ctx context.Context, fallback error) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return cliError{4, ctx.Err()}
	case context.Canceled:
		return cliError{130, ctx.Err()}
	default:
		return fallback
	}
}
