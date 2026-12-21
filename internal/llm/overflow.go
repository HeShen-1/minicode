// overflow.go — 上下文超窗错误分类:识别 Anthropic / OpenAI / GLM / 本地端点
// 返回的「请求超过模型上下文窗口」错误,供 agent loop 自动触发一次紧急压缩后重试,
// 而不是直接宣告整问失败。
package llm

import (
	"errors"
	"net/http"
	"regexp"
)

// strictOverflowSignal 明确指向单次请求上下文长度超限（含智谱 1261）的特征。
var strictOverflowSignal = regexp.MustCompile(`(?i)` +
	`context_length_exceeded|` +
	`maximum context length|` +
	`prompt is too long|` +
	`input is too long|` +
	`exceeds the context|` +
	`context window|` +
	`max_tokens.*exceed|` +
	`"code"\s*:\s*"?1261(?:[^0-9]|$)`)

// overflowSignal 各主流协议与中转的上下文超限特征(HTTP 400/413/422)。
// 智谱 1261 是参数/输入超长错误码。
var overflowSignal = regexp.MustCompile(`(?i)` +
	`context_length_exceeded|` +
	`maximum context length|` +
	`prompt is too long|` +
	`input is too long|` +
	`too many tokens|` +
	`exceeds the context|` +
	`context window|` +
	`token limit exceeded|` +
	`max_tokens.*exceed|` +
	`"code"\s*:\s*"?1261(?:[^0-9]|$)`)

// rateLimitTokenSignal 识别按时间窗口限流（TPM/RPM）的提示，避免把
// "Too many tokens per minute" / "rate_limit" 误判为上下文超窗。
var rateLimitTokenSignal = regexp.MustCompile(`(?i)` +
	`tokens?\s+per\s+(?:minute|second|hour|day)|` +
	`rate[_\s-]?limit`)

func matchesOverflowSignal(s string) bool {
	if !overflowSignal.MatchString(s) {
		return false
	}
	if rateLimitTokenSignal.MatchString(s) && !strictOverflowSignal.MatchString(s) {
		return false
	}
	return true
}

// IsContextOverflow 报告 err 是否属于模型上下文超窗错误。
// 只认 400 / 413 / 422 的 HTTP 错误(避免把鉴权 401/403 或 5xx 误判为超窗)。
func IsContextOverflow(err error) bool {
	if err == nil {
		return false
	}
	status, body, _, _, ok := httpFailure(err)
	if !ok {
		return false
	}
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
	default:
		return false
	}
	var se *StatusError
	if errors.As(err, &se) {
		if se.Classified {
			return se.ContextOverflow
		}
		if se.ContextOverflow {
			return true
		}
		if se.RateLimited {
			return false
		}
	}
	if body != "" {
		_, overflow, rateLimited := decodeNormalizedErrorSignals([]byte(body))
		if overflow {
			return true
		}
		if rateLimited {
			return false
		}
	}
	return matchesOverflowSignal(err.Error())
}
