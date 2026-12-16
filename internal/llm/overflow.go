// overflow.go — 上下文超窗错误分类:识别 Anthropic / OpenAI / GLM / 本地端点
// 返回的「请求超过模型上下文窗口」错误,供 agent loop 自动触发一次紧急压缩后重试,
// 而不是直接宣告整问失败。
package llm

import (
	"net/http"
	"regexp"
)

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
	return overflowSignal.MatchString(body) || overflowSignal.MatchString(err.Error())
}
