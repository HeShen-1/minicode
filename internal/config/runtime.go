package config

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/HeShen-1/minicode/internal/attach"
	"github.com/HeShen-1/minicode/internal/permission"
)

type RuntimeOverrides struct {
	Mode     string
	Provider string
	Model    string
	MaxTurns *int
}

type RuntimeConfig struct {
	Base            string
	Trusted         bool
	Mode            permission.Mode
	CommandCeiling  permission.Mode
	Rules           permission.Rules
	WebFetch        WebFetchConfig
	Attachments     attach.Config
	Agent           AgentSpec
	Selection       Selection
	Effort          string
	ProviderAliases []string
	ProviderChoices []ProviderChoice
	MCP             MCPConfig
	Language        string
	Sources         []string
	Warnings        []string
	Capture         bool
}

type runtimeFile struct {
	WebFetch        WebFetchConfig             `toml:"web_fetch"`
	Language        string                     `toml:"language"`
	DefaultProvider string                     `toml:"default_provider"`
	Providers       map[string]runtimeProvider `toml:"provider"`
	Model           string                     `toml:"model"`
	PrivateCapture  bool                       `toml:"private_capture"`
	Permissions     runtimePermissions         `toml:"permissions"`
	Agent           agentSpec                  `toml:"agent"`
	Effort          string                     `toml:"effort"`
	MCP             map[string]any             `toml:"mcp"`
	Attachments     attachmentsSpec            `toml:"attachments"`
}

type runtimeProvider struct {
	providerSpec
	BaseURL string `toml:"base_url"`
}

type runtimePermissions struct {
	permissionsSpec
	Mode string `toml:"mode"`
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func LoadRuntime(base string, cli RuntimeOverrides) (RuntimeConfig, error) {
	base, err := CanonicalProject(base)
	if err != nil {
		return RuntimeConfig{}, err
	}
	store, err := UserTrustStore()
	if err != nil {
		return RuntimeConfig{}, err
	}
	paths, err := store.Projects()
	if err != nil {
		return RuntimeConfig{}, err
	}
	out := RuntimeConfig{Base: base, Trusted: slices.Contains(paths, base), Sources: []string{"built-in defaults"}}
	globalPath := os.Getenv("MINICODE_CONFIG")
	if globalPath == "" {
		dir, err := configDirectory()
		if err != nil {
			return out, err
		}
		globalPath = filepath.Join(dir, "config.toml")
	}
	effective := runtimeFile{Language: "en", WebFetch: defaultWebFetch()}
	_, _, err = out.readLayer(globalPath, &effective)
	if err != nil {
		return out, err
	}
	projectPath := filepath.Join(base, configFileName)
	project := runtimeFile{WebFetch: defaultWebFetch()}
	meta, projectData, err := out.readLayer(projectPath, &project)
	if err != nil {
		return out, err
	}
	// 项目配置可以切到 plan；run_command 同时受原有档位约束，防止只读白名单变成免审批。
	if effective.Permissions.Mode == "" {
		effective.Permissions.Mode = string(permission.ModeDefault)
	}
	if !out.Trusted && project.Permissions.Mode == string(permission.ModePlan) {
		out.CommandCeiling, err = permission.ParseMode(effective.Permissions.Mode)
		if err != nil {
			return out, err
		}
	}
	presets := providerPresets()
	globalProviders := effective.Providers
	configured := make(map[string]bool, len(globalProviders))
	for _, name := range slices.Sorted(maps.Keys(effective.Providers)) {
		layerProvider(presets, name, effective.Providers[name])
		configured[name] = true
	}
	if meta != nil {
		if out.Trusted {
			effective.Providers = nil
			if _, err := toml.Decode(projectData, &effective); err != nil {
				return out, err
			}
			for _, name := range slices.Sorted(maps.Keys(project.Providers)) {
				layerProvider(presets, name, project.Providers[name])
				configured[name] = true
			}
		} else {
			out.restrictProject(&effective, project, globalProviders, meta)
		}
	}
	out.ProviderAliases = slices.Sorted(maps.Keys(presets))
	if cli.Mode != "" || cli.Provider != "" || cli.Model != "" || cli.MaxTurns != nil {
		out.Sources = append(out.Sources, "CLI flags")
	}
	if cli.Mode != "" {
		effective.Permissions.Mode = cli.Mode
		out.CommandCeiling = ""
	}
	if cli.MaxTurns != nil {
		effective.Agent.MaxTurns = cli.MaxTurns
	}
	out.Language = effective.Language
	out.Capture = effective.PrivateCapture
	out.Effort, err = ParseEffort(effective.Effort)
	if err != nil {
		return out, err
	}
	out.Mode, err = permission.ParseMode(effective.Permissions.Mode)
	if err != nil {
		return out, err
	}
	out.Rules, err = effective.Permissions.validated()
	if err != nil {
		return out, err
	}
	out.WebFetch = effective.WebFetch.Bounded()
	attachments, err := effective.Attachments.resolve()
	if err != nil {
		return out, err
	}
	out.Attachments = attach.Config(attachments)
	out.Rules.AllowHosts = slices.Clone(out.WebFetch.AllowHosts)
	out.Rules.DenyHosts = slices.Clone(out.WebFetch.DenyHosts)
	out.Agent, err = effective.Agent.resolve()
	if err != nil {
		return out, err
	}
	out.MCP, err = parseMCP(effective.MCP)
	if err != nil {
		return out, err
	}
	var (
		name string
		spec runtimeProvider
		ok   bool
	)
	if cli.Provider != "" {
		// 显式指定 provider 时与 Model 正交解耦：不继承顶层 effective.Model，也不把 cli.Model 当成别名劫持。
		spec, ok = presets[cli.Provider]
		if !ok {
			return out, fmt.Errorf("unknown provider alias %q", cli.Provider)
		}
		name = cli.Provider
		if cli.Model != "" {
			spec.Model = cli.Model
		}
	} else {
		var model string
		name, model = effective.DefaultProvider, effective.Model
		if name == "" {
			name = defaultProviderName
			if len(globalProviders) == 1 {
				for k := range globalProviders {
					name = k
				}
			}
			if len(effective.Providers) == 1 && len(globalProviders) == 0 {
				for k := range effective.Providers {
					name = k
				}
			}
			if (len(globalProviders) > 1 || len(effective.Providers) > 1) && model == "" && cli.Model == "" {
				return out, fmt.Errorf("default_provider is required when multiple providers are configured")
			}
		}
		if cli.Model != "" {
			model = cli.Model
		}
		if model != "" {
			if _, isAlias := presets[model]; isAlias {
				name, model = model, ""
			}
		}
		spec, ok = presets[name]
		if !ok {
			return out, fmt.Errorf("unknown provider alias %q", name)
		}
		if model != "" {
			spec.Model = model
		}
	}
	out.Selection, err = resolveRuntimeSelection(name, spec)
	if err != nil {
		return out, err
	}
	if out.Selection.Protocol == "anthropic" && out.Selection.BaseURL == "" {
		out.Selection.BaseURL = os.Getenv("ANTHROPIC_BASE_URL")
		if out.Selection.BaseURL == "" {
			out.Selection.BaseURL = "https://api.anthropic.com"
		}
	}
	if !validEndpoint(out.Selection.BaseURL) {
		return out, fmt.Errorf("[provider.%s] endpoint must be an HTTP(S) URL without credentials, query or fragment", name)
	}
	out.ProviderChoices = buildProviderChoices(presets, configured, out.Selection)
	return out, nil
}

func resolveRuntimeSelection(name string, spec runtimeProvider) (Selection, error) {
	if spec.Protocol == "" {
		return Selection{}, fmt.Errorf("[provider.%s] missing protocol field (supported: \"anthropic\", \"openai-compat\")", name)
	}
	sel := Selection{
		Name:       name,
		Protocol:   spec.Protocol,
		BaseURLEnv: spec.BaseURLEnv,
		BaseURL:    spec.BaseURL,
		APIKeyEnv:  spec.APIKeyEnv,
		Model:      normalizeModelID(spec.Model),
	}
	if sel.Model == "" {
		sel.Model = normalizeModelID(Model())
	}
	if spec.BaseURLEnv != "" {
		v := os.Getenv(spec.BaseURLEnv)
		if v == "" {
			return Selection{}, fmt.Errorf("[provider.%s] base_url_env=%q is empty; set %s in your environment or configure [provider.%s] in ~/.config/minicode/config.toml",
				name, spec.BaseURLEnv, spec.BaseURLEnv, name)
		}
		sel.BaseURL = v
	}
	if spec.APIKeyEnv != "" && os.Getenv(spec.APIKeyEnv) == "" {
		return Selection{}, fmt.Errorf("missing API key for provider %q (model %q): set %s in your environment or configure [provider.%s] in ~/.config/minicode/config.toml",
			name, sel.Model, spec.APIKeyEnv, name)
	}
	return sel, nil
}

func validEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return false
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

func (c *RuntimeConfig) readLayer(path string, dst *runtimeFile) (*toml.MetaData, string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	return c.readLayerData(path, data, dst)
}

func (c *RuntimeConfig) readLayerData(path string, data []byte, dst *runtimeFile) (*toml.MetaData, string, error) {
	md, err := toml.Decode(string(data), dst)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", path, err)
	}
	for _, key := range md.Keys() {
		if isPlaintextCredentialKey(key) {
			return nil, "", fmt.Errorf("%s: plaintext credential field %s is prohibited; use an environment variable reference", path, key)
		}
	}
	unknown := slices.DeleteFunc(md.Undecoded(), func(key toml.Key) bool { return key[0] == "mcp" })
	if len(unknown) > 0 {
		return nil, "", fmt.Errorf("%s: unknown configuration fields %v", path, unknown)
	}
	if md.IsDefined("language") && dst.Language != "en" && dst.Language != "zh" {
		return nil, "", fmt.Errorf("%s: language must be en or zh", path)
	}
	if md.IsDefined("effort") {
		if _, err := ParseEffort(dst.Effort); err != nil {
			return nil, "", fmt.Errorf("%s: %w", path, err)
		}
	}
	if md.IsDefined("permissions", "mode") {
		if _, err := permission.ParseMode(dst.Permissions.Mode); dst.Permissions.Mode == "" || err != nil {
			return nil, "", fmt.Errorf("%s: permissions.mode must be default, work, plan or yolo", path)
		}
	}
	if err := dst.WebFetch.validate(&md); err != nil {
		return nil, "", fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dst.Permissions.validated(); err != nil {
		return nil, "", fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dst.Agent.resolve(); err != nil {
		return nil, "", fmt.Errorf("%s: %w", path, err)
	}
	if _, err := parseMCP(dst.MCP); err != nil {
		return nil, "", fmt.Errorf("%s: %w", path, err)
	}
	for name, p := range dst.Providers {
		for field, value := range map[string]string{"api_key_env": p.APIKeyEnv, "base_url_env": p.BaseURLEnv} {
			if md.IsDefined("provider", name, field) && !envName.MatchString(value) {
				return nil, "", fmt.Errorf("%s: provider.%s.%s must name an environment variable", path, name, field)
			}
		}
		if md.IsDefined("provider", name, "protocol") && p.Protocol != "anthropic" && p.Protocol != "openai-compat" {
			return nil, "", fmt.Errorf("%s: provider.%s.protocol must be anthropic or openai-compat", path, name)
		}
		if md.IsDefined("provider", name, "base_url") && !validEndpoint(p.BaseURL) {
			return nil, "", fmt.Errorf("%s: provider.%s.base_url must be an HTTP(S) URL without credentials, query or fragment", path, name)
		}
		if p.BaseURL != "" && p.BaseURLEnv != "" {
			return nil, "", fmt.Errorf("%s: provider.%s has both base_url and base_url_env", path, name)
		}
	}
	c.Sources = append(c.Sources, path)
	return &md, string(data), nil
}

// isPlaintextCredentialKey 将明文凭据拦截限定在真实凭据位置（顶层、provider.<name> 与 mcp.<name>.env），
// 避免未知旧节表（如 [themes.api_key]）被误判为明文凭据而掩盖 unknown configuration fields 报错。
func isPlaintextCredentialKey(key toml.Key) bool {
	if len(key) == 0 {
		return false
	}
	last := strings.ToLower(key[len(key)-1])
	if (len(key) == 1 || (len(key) == 3 && key[0] == "provider")) && (last == "api_key" || last == "auth_token") {
		return true
	}
	return len(key) >= 4 && key[0] == "mcp" && key[2] == "env" &&
		(strings.Contains(last, "key") || strings.Contains(last, "token") || strings.Contains(last, "secret") || strings.Contains(last, "password"))
}

func (c *RuntimeConfig) restrictProject(dst *runtimeFile, p runtimeFile, globalProviders map[string]runtimeProvider, md *toml.MetaData) {
	for _, key := range []string{"provider", "language", "effort", "agent", "attachments", "mcp", "private_capture"} {
		if md.IsDefined(key) {
			c.Warnings = append(c.Warnings, "untrusted project: ignored "+key)
		}
	}
	for _, key := range []string{"allow_commands", "grant_scope_tools"} {
		if md.IsDefined("permissions", key) {
			c.Warnings = append(c.Warnings, "untrusted project: ignored permissions."+key)
		}
	}
	c.restrictWebFetch(&dst.WebFetch, p.WebFetch, md)
	dst.Permissions.DenyCommands = append(dst.Permissions.DenyCommands, p.Permissions.DenyCommands...)
	dst.Permissions.ProtectPaths = append(dst.Permissions.ProtectPaths, p.Permissions.ProtectPaths...)
	switch p.Permissions.Mode {
	case string(permission.ModePlan):
		dst.Permissions.Mode = p.Permissions.Mode
	case "":
	default:
		if p.Permissions.Mode != dst.Permissions.Mode {
			c.Warnings = append(c.Warnings, "untrusted project: ignored permissions.mode; only plan may override")
		}
	}
	alias := p.DefaultProvider
	if p.Model != "" {
		alias = p.Model
	}
	if alias != "" {
		if _, ok := globalProviders[alias]; ok || (alias == defaultProviderName && dst.DefaultProvider == "" && len(globalProviders) == 0) {
			dst.DefaultProvider, dst.Model = alias, ""
		} else {
			c.Warnings = append(c.Warnings, "untrusted project: ignored model selection; use a provider alias configured in the global config")
		}
	}
}

func providerPresets() map[string]runtimeProvider {
	return map[string]runtimeProvider{
		"default":    {providerSpec: providerSpec{Protocol: "anthropic"}},
		"anthropic":  preset("anthropic", "https://api.anthropic.com", "ANTHROPIC_API_KEY", "claude-sonnet-4-6"),
		"openai":     preset("openai-compat", "https://api.openai.com/v1", "OPENAI_API_KEY", "gpt-5"),
		"deepseek":   preset("openai-compat", "https://api.deepseek.com", "DEEPSEEK_API_KEY", "deepseek-chat"),
		"glm":        preset("openai-compat", "https://open.bigmodel.cn/api/paas/v4", "GLM_API_KEY", "glm-4.7"),
		"openrouter": preset("openai-compat", "https://openrouter.ai/api/v1", "OPENROUTER_API_KEY", "openai/gpt-5"),
	}
}

func preset(protocol, base, keyEnv, model string) runtimeProvider {
	return runtimeProvider{providerSpec: providerSpec{Protocol: protocol, APIKeyEnv: keyEnv, Model: model}, BaseURL: base}

}

func layerProvider(providers map[string]runtimeProvider, name string, src runtimeProvider) {
	p := providers[name]
	if src.Protocol != "" {
		p.Protocol = src.Protocol
	}
	if src.BaseURL != "" || src.BaseURLEnv != "" {
		p.BaseURL, p.BaseURLEnv = src.BaseURL, src.BaseURLEnv
	}
	if src.APIKeyEnv != "" {
		p.APIKeyEnv = src.APIKeyEnv
	}
	if src.Model != "" {
		p.Model = src.Model
	}
	if cleaned := normalizeModelList(src.Models); len(cleaned) > 0 {
		p.Models = cleaned
	}
	providers[name] = p
}

func (c RuntimeConfig) SystemPrompt(interactive bool) (string, []string, error) {
	return c.SystemPromptContext(context.Background(), interactive)
}

func (c RuntimeConfig) SystemPromptContext(ctx context.Context, interactive bool) (string, []string, error) {
	approval := "Requests requiring approval are denied."
	if interactive {
		approval = "Request approval when the permission policy requires it."
	}
	prompt := fmt.Sprintf("You are minicode, a coding assistant.\nWorking directory: %s\nOperating system: %s\nPermission mode: %s\n%s",
		c.Base, runtime.GOOS, c.Mode, approval)
	switch c.Mode {
	case permission.ModePlan:
		prompt += "\nExplore in read-only mode and present a plan."
	case permission.ModeWork:
		prompt += "\nCommands on the allowlist can run automatically."
	case permission.ModeDefault:
		prompt += "\nSafe read-only commands may run automatically. Other commands require approval."
	case permission.ModeYolo:
		prompt += "\nCommands may run automatically, subject to deny rules and safety checks."
	}
	if c.Language == "zh" {
		prompt += "\n默认用中文回答，用户明确指定语言时遵从其要求。"
	} else {
		prompt += "\nRespond in English unless the user asks for another language."
	}
	root, err := os.OpenRoot(c.Base)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	// 仅读取工作区根目录下的普通文件，绝不跟随指向敏感文件的符号链接或阻塞在 FIFO 上。
	readRegular := func(name string) ([]byte, error) {
		info, err := root.Lstat(name)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, os.ErrNotExist
		}
		f, err := root.Open(name)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		openedInfo, err := f.Stat()
		if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
			return nil, os.ErrNotExist
		}
		return io.ReadAll(f)
	}
	text, source, truncated, err := loadInstructions(c.Agent, readRegular)
	if err != nil {
		return prompt, nil, err
	}
	var sources []string
	if source != "" {
		prompt = appendInstructions(prompt, text, source, truncated, nil)
		sources = append(sources, filepath.Join(c.Base, source))
	}
	if snapshot := gitSnapshot(ctx, c.Base); snapshot != "" {
		prompt += "\n\n## Workspace Git status (working-tree data)\n" + snapshot
		sources = append(sources, GitStatusSource)
	}
	return prompt, sources, nil
}
