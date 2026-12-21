package llm

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// RequestCapture 在 HTTP 发送前从最终正文取证，不证明服务端已收到。
// Payload 可能含用户数据及图片，仅供显式启用的私有捕获，不随审计摘要序列化。
// 端点只留来源，代理路径、查询参数和 userinfo 都可能含凭据。
type RequestCapture struct {
	CaptureMode                          string
	Model, RedactedEndpoint              string
	Payload                              []byte `json:"-"`
	SystemPromptBytes                    int
	SystemPromptDigest, ToolSchemaDigest string
	ToolSchemaNames, MessageOrder        []string
	EffectiveOptions                     map[string]any
}

type requestKey struct{}

// WithRequestObserver 仅在当前调用链启用。回调按注册顺序共享只读正文副本，不接收请求头。
func WithRequestObserver(ctx context.Context, fn func(RequestCapture)) context.Context {
	if fn == nil {
		return ctx
	}
	if previous, _ := ctx.Value(requestKey{}).(func(RequestCapture)); previous != nil {
		return context.WithValue(ctx, requestKey{}, func(r RequestCapture) { previous(r); fn(r) })
	}
	return context.WithValue(ctx, requestKey{}, fn)
}

// SDK 在 NewStreaming 时才写入 stream，必须在 SDK 序列化之后观察。
func captureMiddleware(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	observeRequest(req)
	return next(req)
}

func observeRequest(req *http.Request) {
	fn, _ := req.Context().Value(requestKey{}).(func(RequestCapture))
	if fn == nil || req.GetBody == nil {
		return
	}
	body, err := req.GetBody()
	if err != nil {
		return
	}
	defer body.Close()
	payload, err := io.ReadAll(body)
	if err != nil {
		return
	}
	var wire struct {
		Model  string
		System []struct {
			Text  string
			Cache json.RawMessage `json:"cache_control"`
		}
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
		Tools           json.RawMessage
		MaxTokens       *int `json:"max_tokens"`
		Stream          bool
		StreamOptions   *chatStreamOptions `json:"stream_options"`
		Thinking        map[string]any
		ReasoningEffort string `json:"reasoning_effort"`
	}
	if json.Unmarshal(payload, &wire) != nil {
		return
	}
	c := RequestCapture{
		CaptureMode: "sent", Payload: payload, Model: wire.Model,
		RedactedEndpoint: req.URL.Scheme + "://" + req.URL.Host,
		EffectiveOptions: map[string]any{"stream": wire.Stream},
	}
	if wire.StreamOptions != nil {
		c.EffectiveOptions["stream_options"] = map[string]any{"include_usage": wire.StreamOptions.IncludeUsage}
	}
	if wire.MaxTokens != nil {
		c.EffectiveOptions["max_tokens"] = *wire.MaxTokens
	}
	if wire.Thinking != nil {
		c.EffectiveOptions["thinking"] = wire.Thinking
	}
	if wire.ReasoningEffort != "" {
		c.EffectiveOptions["reasoning_effort"] = wire.ReasoningEffort
	}
	// 按发送顺序拼接原文，不插入额外分隔符，字节数与指纹采用同一口径。
	system := sha256.New()
	if len(wire.System) > 0 {
		c.EffectiveOptions["prompt_cache"] = false
		for _, block := range wire.System {
			system.Write([]byte(block.Text))
			c.SystemPromptBytes += len(block.Text)
			if len(block.Cache) > 0 {
				c.EffectiveOptions["prompt_cache"] = true
			}
		}
	}
	for _, m := range wire.Messages {
		c.MessageOrder = append(c.MessageOrder, m.Role)
		if len(wire.System) > 0 && m.Role == "user" && c.EffectiveOptions["prompt_cache"] == false {
			var blocks []struct {
				Cache json.RawMessage `json:"cache_control"`
			}
			_ = json.Unmarshal(m.Content, &blocks)
			for _, b := range blocks {
				if len(b.Cache) > 0 {
					c.EffectiveOptions["prompt_cache"] = true
				}
			}
		}
		if m.Role == "system" {
			var text string
			_ = json.Unmarshal(m.Content, &text)
			system.Write([]byte(text))
			c.SystemPromptBytes += len(text)
		}
	}
	var tools []struct {
		Name     string
		Cache    json.RawMessage `json:"cache_control"`
		Function struct{ Name string }
	}
	if len(wire.Tools) > 0 {
		_ = json.Unmarshal(wire.Tools, &tools)
	}
	for _, t := range tools {
		if len(t.Cache) > 0 {
			c.EffectiveOptions["prompt_cache"] = true
		}
		name := t.Name
		if name == "" {
			name = t.Function.Name
		}
		c.ToolSchemaNames = append(c.ToolSchemaNames, name)
	}
	c.SystemPromptDigest = fmt.Sprintf("%x", system.Sum(nil))
	c.ToolSchemaDigest = fmt.Sprintf("%x", sha256.Sum256(wire.Tools))
	fn(c)
}
