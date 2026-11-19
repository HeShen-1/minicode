// models.go:模型清单(#33 /model 无参候选):向当前后端拉可用模型列表,
// 让 /model 直选模型。两协议走同一形状 GET …/models({"data":[{"id":…}]}):
//   - anthropic:{base}/v1/models,头 x-api-key + Bearer + anthropic-version
//   - openai-compat:{base}/models,头 Bearer(base 与 chat/completions 同源,
//     含不含 /v1 由配置决定,DeepSeek 根路径两种都收)
//
// 密钥只从环境变量读,不落盘、不进错误信息;拉不到就是错误,调用方回落
// provider 候选(绝不让选模型失败挡住 /model 本身)。
package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// modelListResp 两协议共用的响应信封(anthropic 与 openai-compat 同形)。
type modelListResp struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// FetchModelIDs 拉当前后端的模型 id 清单(保持后端返回序)。
//   - protocol: "anthropic" / "openai-compat"
//   - baseURL: 已解析的 base(config.Selection.BaseURL);anthropic 空时读
//     ANTHROPIC_BASE_URL,再空落官方 https://api.anthropic.com
//   - apiKeyEnv: 显式声明的密钥环境变量名;空按协议读默认
//     (anthropic: ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY)
func FetchModelIDs(protocol, baseURL, apiKeyEnv string) ([]string, error) {
	var url, key string
	anthropic := protocol == "anthropic"
	switch protocol {
	case "anthropic":
		if baseURL == "" {
			baseURL = os.Getenv("ANTHROPIC_BASE_URL")
		}
		if baseURL == "" {
			baseURL = "https://api.anthropic.com"
		}
		url = strings.TrimRight(baseURL, "/") + "/v1/models?limit=1000"
		key = firstNonEmptyEnv(apiKeyEnv, "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY")
	case "openai-compat":
		if baseURL == "" {
			return nil, fmt.Errorf("openai-compat 未配置 base_url_env,拉不到模型清单")
		}
		url = strings.TrimRight(baseURL, "/") + "/models"
		key = firstNonEmptyEnv(apiKeyEnv)
	default:
		return nil, fmt.Errorf("未知协议 %q", protocol)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if anthropic {
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
		if anthropic {
			req.Header.Set("x-api-key", key)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("模型清单 HTTP %d", resp.StatusCode)
	}
	var parsed modelListResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		if strings.TrimSpace(m.ID) != "" {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}

// firstNonEmptyEnv 依序取第一个非空环境变量(全空返回 "")。
func firstNonEmptyEnv(names ...string) string {
	for _, n := range names {
		if n != "" && os.Getenv(n) != "" {
			return os.Getenv(n)
		}
	}
	return ""
}
