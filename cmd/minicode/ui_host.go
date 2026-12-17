package main

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/HeShen-1/minicode/internal/attach"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/history"
	"github.com/HeShen-1/minicode/internal/i18n"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/runner"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/ui"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
)

func runNewUI(cmd *cobra.Command) error {
	cmd.SilenceUsage = true
	if cmd.Flags().Changed("timeout") {
		return usageError("--timeout requires --print")
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	engine, host, opts, err := buildUIHost(cmd, func(lang i18n.Lang) error {
		if needs, err := config.NeedsFirstRunSetup(); err == nil && needs {
			return maybeFirstRunSetup(os.Stdin, os.Stdout, os.Stderr, string(lang))
		}
		return nil
	})
	if err != nil {
		return printContextError(ctx, err)
	}
	defer engine.Close()
	opts.Input, opts.Output = os.Stdin, os.Stdout
	if w, h, err := term.GetSize(os.Stdout.Fd()); err == nil && w > 0 && h > 0 {
		opts.InitialWidth, opts.InitialHeight = w, h
	} else {
		opts.InitialWidth, opts.InitialHeight = 80, 24
	}
	if err := ui.Run(ctx, opts); err != nil {
		return printContextError(ctx, err)
	}
	if summary := formatExitSummary(engine.SessionID(), engine.Usage(), host.currentLang()); summary != "" {
		_, _ = fmt.Fprint(os.Stdout, summary)
	}
	return nil
}

func newUIHost(cmd *cobra.Command, setup func(i18n.Lang) error) (*runner.Engine, ui.Options, error) {
	engine, _, opts, err := buildUIHost(cmd, setup)
	return engine, opts, err
}

func buildUIHost(cmd *cobra.Command, setup func(i18n.Lang) error) (*runner.Engine, uiHost, ui.Options, error) {
	resumeID, latest, disabled, err := sessionFlags(cmd)
	if err != nil {
		return nil, uiHost{}, ui.Options{}, err
	}
	overrides, err := runtimeOverrides(cmd)
	if err != nil {
		return nil, uiHost{}, ui.Options{}, err
	}
	langFlag, _ := cmd.Flags().GetString("lang")
	var lang i18n.Lang
	if cmd.Flags().Changed("lang") {
		lang, err = i18n.ParseLang(langFlag)
		if err != nil {
			return nil, uiHost{}, ui.Options{}, cliError{2, err}
		}
	}
	if setup != nil {
		if err := setup(lang); err != nil {
			return nil, uiHost{}, ui.Options{}, err
		}
	}
	stderr := cmd.ErrOrStderr()
	cfg, err := loadCLIRuntime(stderr, config.BaseDir(), overrides)
	if err != nil {
		return nil, uiHost{}, ui.Options{}, err
	}
	if lang == "" {
		lang = i18n.Lang(cfg.Language)
		if lang == "" {
			lang = i18n.LangEN
		}
	}
	model, err := runtimeModel(cfg)
	if err != nil {
		return nil, uiHost{}, ui.Options{}, err
	}
	var root string
	if !disabled {
		root = sessions.Dir()
		if root == "" {
			fmt.Fprintln(stderr, "Session recording is unavailable: cannot resolve the home directory.")
		}
	}
	engine := runner.New(cfg, model, sessions.New(root))
	if err := restoreUISession(engine, stderr, resumeID, latest); err != nil {
		engine.Close()
		return nil, uiHost{}, ui.Options{}, cliError{2, err}
	}
	if cfg.CommandCeiling != "" {
		fmt.Fprintln(stderr, uiModeSummary(cfg))
	}
	history.SetLimits(cfg.Agent.ToolOutputMaxLines, cfg.Agent.ToolOutputMaxChars)
	host := uiHost{
		engine:      engine,
		base:        cfg.Base,
		sessionRoot: root,
		overrides:   overrides,
		lang:        lang,
		attachCfg:   cfg.Attachments,
	}
	ws := probeWorkspaceMeta(cmd.Context(), cfg.Base)
	return engine, host, ui.Options{
		Runner: engine, WorkDir: cfg.Base, Workspace: ws, ProviderName: cfg.Selection.Name, ModelName: engine.ModelName(), Effort: engine.Effort(), Mode: engine.Mode(), Lang: lang,
		ListFiles: host.listFiles, PasteImage: host.pasteImage, AttachFile: host.attachFile, QueryTheme: true,
		Hooks: ui.HostHooks{
			OnNew: host.reset, OnResume: host.resume, OnModel: host.model, OnProvider: host.provider, OnEffort: host.effort,
			OnCompact: host.compact, OnMode: host.mode, OnMCP: host.mcp, OnInspect: host.inspect,
			ListModels: host.listModels, ListProviders: host.listProviders, ListSessions: host.listSessions,
		},
	}, nil
}

func restoreUISession(engine *runner.Engine, stderr io.Writer, id string, latest bool) error {
	if latest {
		rows, err := engine.ListSessions()
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			fmt.Fprintln(stderr, "No previous session in this workspace. Starting a new conversation.")
			return nil
		}
		id = "latest"
	}
	if id != "" {
		n, err := engine.Resume(id)
		if err != nil {
			return fmt.Errorf("resume %q: %w", id, err)
		}
		fmt.Fprintln(stderr, resumedSession(engine.SessionID(), n))
	}
	return nil
}

type uiHost struct {
	engine      *runner.Engine
	base        string
	sessionRoot string
	overrides   config.RuntimeOverrides
	lang        i18n.Lang
	attachCfg   attach.Config
}

func (h uiHost) pasteImage(ctx context.Context) (attach.Result, error) {
	res := attach.ReadClipboardImage(ctx, h.attachCfg)
	return res, res.Err
}

func (h uiHost) attachFile(ctx context.Context, path string) (attach.Result, error) {
	res := attach.LoadImageFile(ctx, h.base, path, h.attachCfg)
	return res, res.Err
}

func (h uiHost) reset(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	h.engine.Reset()
	return "", nil
}

func (h uiHost) resume(ctx context.Context, target string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if h.sessionRoot == "" {
		return "Session recording is disabled.", nil
	}
	if target != "" {
		n, err := h.engine.Resume(target)
		if err != nil {
			return "", err
		}
		return resumedSession(h.engine.SessionID(), n), nil
	}
	rows, err := h.engine.ListSessions()
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "No previous sessions in this workspace.", nil
	}
	var out strings.Builder
	for _, row := range rows[:min(20, len(rows))] {
		fmt.Fprintf(&out, "%s  %s  ·  %d turns\n", row.ID, row.StartedAt.Format("2006-01-02 15:04"), row.UserTurns)
	}
	return out.String(), nil
}

func resumedSession(id string, count int) string {
	return fmt.Sprintf("Resumed %s · %d messages restored.", id, count)
}

func (h uiHost) model(ctx context.Context, name string) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	curSel := h.engine.Config().Selection
	if name == "" {
		return "", fmt.Sprintf("Model: %s (provider: %s)", h.engine.ModelName(), curSel.Name), nil
	}
	// 仅在当前活跃供应商上热切模型，显式锁定 Provider 避免意外跳回 default_provider。
	overrides := h.overrides
	if curSel.Name != "" {
		overrides.Provider = curSel.Name
	}
	overrides.Model = name
	var diagnostics strings.Builder
	cfg, err := loadCLIRuntime(&diagnostics, h.base, overrides)
	if err != nil {
		return "", "", sanitizeConfigLoadErr(err)
	}
	model, err := runtimeModel(cfg)
	if err != nil {
		return "", "", fmt.Errorf("%s%s", ui.SanitizeBlock(diagnostics.String()), ui.SanitizeInline(err.Error()))
	}
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	h.engine.SetModel(cfg, model)
	return cfg.Selection.Model, fmt.Sprintf("%sModel: %s", diagnostics.String(), cfg.Selection.Model), nil
}

func (h uiHost) compact(ctx context.Context) (string, error) {
	audit, err := h.engine.Compact(ctx)
	if err != nil {
		return "", err
	}
	if audit == nil || audit.Fallback == "no_safe_boundary" {
		return "Nothing to compact.", nil
	}
	summary := fmt.Sprintf("Compaction · %d → %d tokens (%s)", audit.TokensBefore, audit.TokensAfter, audit.TriggerReason)
	if audit.Fallback != "" {
		summary += " · " + audit.Fallback
	}
	return summary, nil
}

func (h uiHost) mode(ctx context.Context, mode string) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if mode != "" {
		parsed, err := permission.ParseMode(mode)
		if err != nil {
			return "", "", err
		}
		h.engine.SetMode(parsed)
	}
	return string(h.engine.Mode()), uiModeSummary(h.engine.Config()), nil
}

func uiModeSummary(cfg config.RuntimeConfig) string {
	summary := fmt.Sprintf("Mode: %s", cfg.Mode)
	if cfg.CommandCeiling != "" {
		summary += fmt.Sprintf(" · Commands also subject to %s policy (untrusted project)", cfg.CommandCeiling)
	}
	return summary
}

func (h uiHost) mcp(ctx context.Context) (string, error) {
	return strings.Join(h.engine.MCPStatus(), "\n"), ctx.Err()
}

func (h uiHost) inspect(ctx context.Context, args string) (string, error) {
	turn, err := inspectTurn(args)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if h.sessionRoot == "" {
		return "Session recording is disabled.", nil
	}
	id := h.engine.SessionID()
	if id == "" {
		return i18n.For(h.currentLang()).SlashInspectEmpty, nil
	}
	report, err := readInspection(h.sessionRoot, h.base, id, turn)
	if err != nil {
		return "", err
	}
	if len(report.Requests)+len(report.Compactions)+len(report.Tools)+len(report.Usage) == 0 {
		if turn > 0 {
			return fmt.Sprintf("No inspect records for turn %d.", turn), nil
		}
		return i18n.For(h.currentLang()).SlashInspectEmpty, nil
	}
	var out strings.Builder
	if err := writeInspection(&out, report); err != nil {
		return "", err
	}
	return out.String(), nil
}

func inspectTurn(args string) (int, error) {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return 0, nil
	}
	if len(fields) == 2 && fields[0] == "--turn" {
		fields = fields[1:]
	} else if len(fields) == 1 && strings.HasPrefix(fields[0], "--turn=") {
		fields[0] = strings.TrimPrefix(fields[0], "--turn=")
	}
	if len(fields) == 1 {
		if turn, err := strconv.Atoi(fields[0]); err == nil && turn > 0 {
			return turn, nil
		}
	}
	return 0, fmt.Errorf("usage: /inspect [--turn N] (N ≥ 1)")
}

func (h uiHost) listFiles(ctx context.Context) ([]string, error) {
	const limit = 2000
	var files []string
	err := filepath.WalkDir(h.base, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if path != h.base && os.IsPermission(walkErr) {
				return nil
			}
			return walkErr
		}
		if path == h.base {
			return nil
		}
		name := entry.Name()
		if entry.IsDir() {
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "bin" {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() && !strings.HasPrefix(name, ".") {
			rel, err := filepath.Rel(h.base, path)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
			if len(files) == limit {
				return fs.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	return files, ctx.Err()
}
