package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// GlobalConfigPath resolves the same user config path as LoadRuntime.
func GlobalConfigPath() (string, error) {
	if path := os.Getenv("MINICODE_CONFIG"); path != "" {
		return path, nil
	}
	dir, err := configDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.toml"), nil
}

type SetupInput struct {
	ProviderName string
	Protocol     string
	BaseURL      string
	APIKeyEnv    string
	Model        string
	Language     string
}

// SetupInputError identifies the field the wizard should prompt for again.
type SetupInputError struct {
	Field   string
	message string
}

func (e *SetupInputError) Error() string { return e.message }

var providerAlias = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ValidateSetupInput validates the user-facing fields in prompt order.
func ValidateSetupInput(in SetupInput) error {
	switch {
	case !providerAlias.MatchString(in.ProviderName):
		return &SetupInputError{"provider", "provider alias must contain only letters, digits, underscores, or hyphens"}
	case in.Protocol != "anthropic" && in.Protocol != "openai-compat":
		return &SetupInputError{"protocol", "protocol must be anthropic or openai-compat"}
	case !validEndpoint(in.BaseURL) || strings.Contains(in.BaseURL, "#"):
		return &SetupInputError{"base_url", "base_url must be an HTTP(S) URL without credentials, query or fragment"}
	case strings.TrimSpace(stripModelSuffix(in.Model)) == "":
		return &SetupInputError{"model", "model must be non-empty"}
	case in.APIKeyEnv != "" && (!envName.MatchString(in.APIKeyEnv) ||
		strings.HasPrefix(in.APIKeyEnv, "sk_live_") || strings.HasPrefix(in.APIKeyEnv, "sk_test_")):
		return &SetupInputError{"api_key_env", "api_key_env must be an environment variable name such as OPENAI_API_KEY; TOML stores only variable names, never plaintext secrets"}
	case in.Language != "en" && in.Language != "zh":
		return &SetupInputError{"language", "language must be en or zh"}
	default:
		return nil
	}
}

// WriteGlobalConfig validates and atomically updates the global setup configuration,
// preserving existing unrelated sections and other configured providers when the file decodes cleanly.
func WriteGlobalConfig(path string, in SetupInput) error {
	if err := ValidateSetupInput(in); err != nil {
		return err
	}
	doc := make(map[string]any)
	data, err := os.ReadFile(path)
	if err == nil {
		var existing map[string]any
		if _, decErr := toml.Decode(string(data), &existing); decErr == nil && existing != nil {
			doc = existing
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	providers, ok := doc["provider"].(map[string]any)
	if !ok || providers == nil {
		providers = make(map[string]any)
	}
	entry := map[string]any{
		"protocol": in.Protocol,
		"base_url": in.BaseURL,
		"model":    in.Model,
	}
	if in.APIKeyEnv != "" {
		entry["api_key_env"] = in.APIKeyEnv
	}
	providers[in.ProviderName] = entry
	doc["provider"] = providers
	doc["language"] = in.Language
	doc["default_provider"] = in.ProviderName
	// 清除旧顶层 model 覆盖，避免新保存的默认供应商模型被旧顶层配置静默覆盖。
	delete(doc, "model")

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".minicode-setup-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	writeErr := toml.NewEncoder(tmp).Encode(doc)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}

	// 复用 LoadRuntime 的配置层校验，允许用户保存后再导出密钥。
	// 完整加载还会读取当前工程、信任库和进程环境，不能验证指定的临时文件。
	loaded := runtimeFile{WebFetch: defaultWebFetch()}
	var cfg RuntimeConfig
	if _, _, err := cfg.readLayer(tmp.Name(), &loaded); err != nil {
		return fmt.Errorf("validate generated global config: %w", err)
	}
	return os.Rename(tmp.Name(), path)
}

// NeedsFirstRunSetup reports whether an interactive host should offer setup.
func NeedsFirstRunSetup() (bool, error) {
	path, err := GlobalConfigPath()
	if err != nil {
		return false, err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "DEEPSEEK_API_KEY", "GLM_API_KEY", "OPENROUTER_API_KEY"} {
		if os.Getenv(name) != "" {
			return false, nil
		}
	}
	return true, nil
}
