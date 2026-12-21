package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"

	"github.com/HeShen-1/minicode/internal/textcut"
)

// GenerateStream 同参数流式:POST /chat/completions 的 SSE,解析 data: 行与 [DONE]。
// 请求级失败(建连/取消/非 200/HTTP 200 JSON 错误信封)走返回值 error;
// 流中途失败走 EventError 事件,之后不再有 Done。
func (m *OpenAICompatModel) GenerateStream(ctx context.Context, system string, tis []ToolInfo, msgs []Message, opts map[string]any) (iter.Seq[StreamEvent], error) {
	httpReq, err := m.newChatHTTPPost(ctx, system, tis, msgs, opts, true)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "text/event-stream")
	observeRequest(httpReq)
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai-compat: 请求失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, decodeChatError(resp, raw)
	}
	// 部分兼容中转在流式请求出错时仍返回 HTTP 200 + application/json 错误信封而非 SSE data: 行；
	// 严格解析 JSON，非法/截断 JSON 或缺少 error 的非 SSE 响应均明确报错，不退化成空 EventDone。
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		raw, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("openai-compat: 读响应失败: %w", err)
		}
		var env struct {
			Error json.RawMessage `json:"error"`
			Usage *chatUsage      `json:"usage"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, fmt.Errorf("openai-compat: 响应不是合法 JSON: %w", err)
		}
		if !hasJSONValue(env.Error) {
			return nil, fmt.Errorf("openai-compat: 流式请求收到非 SSE 的 JSON 响应")
		}
		envErr := decodeChatEnvelopeError(raw, env.Error, resp.Header)
		if env.Usage == nil {
			return nil, envErr
		}
		u := env.Usage.counts()
		return func(yield func(StreamEvent) bool) {
			if !yield(StreamEvent{Kind: EventUsage, Usage: u}) {
				return
			}
			yield(StreamEvent{Kind: EventError, Err: envErr})
		}, nil
	}
	return streamChatEvents(resp.Body, resp.Header), nil
}

func isSSEMetaField(line string) bool {
	return strings.HasPrefix(line, "event:") || strings.HasPrefix(line, "id:") || strings.HasPrefix(line, "retry:")
}

// nonSSEBuffer 以 O(N) 线性追加暂存混入 SSE 流的非 SSE 行，并追踪顶层 JSON 对象花括号深度，
// 仅在对象闭合时触发一次 json.Unmarshal，避免多行缩进 JSON 引发 O(N^2) 拷贝与重复解析。
type nonSSEBuffer struct {
	buf       bytes.Buffer
	started   bool
	depth     int
	inString  bool
	escaped   bool
	completed bool
}

const maxNonSSEBytes = 1 << 20

func (b *nonSSEBuffer) len() int { return b.buf.Len() }

func (b *nonSSEBuffer) appendLine(line string) (objectComplete, overflowed bool) {
	add := len(line)
	if b.buf.Len() > 0 {
		add++
	}
	if b.buf.Len()+add > maxNonSSEBytes {
		return false, true
	}
	if b.buf.Len() > 0 {
		b.buf.WriteByte('\n')
	}
	b.buf.WriteString(line)
	if b.completed {
		return false, false
	}
	for i := 0; i < len(line); i++ {
		c := line[i]
		if !b.started {
			if c == ' ' || c == '\t' || c == '\r' {
				continue
			}
			if c != '{' {
				b.completed = true
				return false, false
			}
			b.started = true
			b.depth = 1
			continue
		}
		if b.inString {
			if b.escaped {
				b.escaped = false
			} else if c == '\\' {
				b.escaped = true
			} else if c == '"' {
				b.inString = false
			}
			continue
		}
		switch c {
		case '"':
			b.inString = true
		case '{':
			b.depth++
		case '}':
			b.depth--
			if b.depth == 0 {
				b.completed = true
				return true, false
			}
		}
	}
	return false, false
}

// tryParseBareJSONError 尝试把累计的非 SSE 字节解析为携带 error 字段的 JSON 对象；
// 用于识别 text/plain 或混入 SSE 流中的裸 JSON 错误（单行或多行缩进）。
func tryParseBareJSONError(raw []byte) (json.RawMessage, *chatUsage, bool) {
	var env struct {
		Error json.RawMessage `json:"error"`
		Usage *chatUsage      `json:"usage"`
	}
	if json.Unmarshal(raw, &env) == nil && hasJSONValue(env.Error) {
		return env.Error, env.Usage, true
	}
	return nil, nil, false
}

// emitNonSSEError 把累计的非 SSE 文本转成 EventUsage（若同帧携带）+ EventError。
func emitNonSSEError(raw []byte, header http.Header, yield func(StreamEvent) bool) {
	if errField, usage, ok := tryParseBareJSONError(raw); ok {
		if usage != nil && !yield(StreamEvent{Kind: EventUsage, Usage: usage.counts()}) {
			return
		}
		yield(StreamEvent{Kind: EventError, Err: decodeChatEnvelopeError(raw, errField, header)})
		return
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) > 500 {
		trimmed = textcut.Cut(trimmed, 500)
	}
	yield(StreamEvent{Kind: EventError, Err: fmt.Errorf("openai-compat: 流响应不是合法 SSE: %s", trimmed)})
}

// streamChatEvents 解析 OpenAI 兼容 SSE:空行/注释行跳过,只有 data: 行携带
// 数据;[DONE] 结束。chunk 不是合法 JSON 或携带 error 信封 → EventError
// 并立即终止(严格遵守 Error 后无 Done 契约);任何混入流中(无论出现在
// data: 之前或之后)的非 SSE 裸 JSON 错误或非法正文同样立即转成 EventError。
func streamChatEvents(body io.ReadCloser, header http.Header) iter.Seq[StreamEvent] {
	return func(yield func(StreamEvent) bool) {
		defer body.Close()
		scn := bufio.NewScanner(body)
		scn.Buffer(make([]byte, 64*1024), 8*1024*1024)
		acc := newChatStreamAcc()
		var nonSSE nonSSEBuffer
		for scn.Scan() {
			line := strings.TrimSpace(scn.Text())
			if line == "" || strings.HasPrefix(line, ":") {
				continue
			}
			if !strings.HasPrefix(line, "data:") {
				if isSSEMetaField(line) {
					if nonSSE.len() > 0 {
						emitNonSSEError(nonSSE.buf.Bytes(), header, yield)
						return
					}
					continue
				}
				complete, overflowed := nonSSE.appendLine(line)
				if overflowed {
					err := fmt.Errorf("openai-compat: 非 SSE 响应超过上限 (%d 字节)", maxNonSSEBytes)
					acc.err = err
					yield(StreamEvent{Kind: EventError, Err: err})
					return
				}
				if complete {
					raw := nonSSE.buf.Bytes()
					if errField, usage, ok := tryParseBareJSONError(raw); ok {
						if usage != nil && !yield(StreamEvent{Kind: EventUsage, Usage: usage.counts()}) {
							return
						}
						err := decodeChatEnvelopeError(raw, errField, header)
						acc.err = err
						yield(StreamEvent{Kind: EventError, Err: err})
						return
					}
				}
				continue
			}
			if nonSSE.len() > 0 {
				emitNonSSEError(nonSSE.buf.Bytes(), header, yield)
				return
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				break
			}
			var chunk chatStreamChunk
			if err := json.Unmarshal([]byte(data), &chunk); err != nil {
				yield(StreamEvent{Kind: EventError, Err: fmt.Errorf("openai-compat: 流 chunk 不是合法 JSON: %w", err)})
				return
			}
			if hasJSONValue(chunk.Error) {
				if chunk.Usage != nil {
					u := chunk.Usage.counts()
					acc.usage = u
					acc.usageSeen = true
					if !yield(StreamEvent{Kind: EventUsage, Usage: u}) {
						return
					}
				}
				err := decodeChatEnvelopeError([]byte(data), chunk.Error, header)
				acc.err = err
				yield(StreamEvent{Kind: EventError, Err: err})
				return
			}
			for _, ev := range acc.consume(chunk) {
				if !yield(ev) || ev.Kind == EventError {
					return
				}
			}
		}
		if err := scn.Err(); err != nil {
			yield(StreamEvent{Kind: EventError, Err: fmt.Errorf("openai-compat: 读流失败: %w", err)})
			return
		}
		if nonSSE.len() > 0 {
			emitNonSSEError(nonSSE.buf.Bytes(), header, yield)
			return
		}
		for _, ev := range acc.finish() {
			if !yield(ev) {
				return
			}
		}
	}
}

// chatStreamChunk 是流式 chunk 的形状:可选 error 信封 + delta 增量 + finish_reason + 可选 usage
// (usage 可能随 finish chunk 同来,也可能在末尾独立 chunk,字段都可缺席)。
type chatStreamChunk struct {
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Index int `json:"index"`
		Delta struct {
			Content          json.RawMessage      `json:"content"`
			ReasoningContent json.RawMessage      `json:"reasoning_content"`
			Reasoning        json.RawMessage      `json:"reasoning"`
			ToolCalls        []chatStreamToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason any `json:"finish_reason"` // null 或 string
	} `json:"choices"`
	Usage *chatUsage `json:"usage"`
}

type chatStreamToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// chatStreamAcc 把流 chunk 翻译成事件:文本/usage 即到即发(消费方以最后一次
// Usage 为准),tool_calls 按 delta.tool_calls 的 index 与 id 拼装,仅在非空
// finish_reason 或 [DONE] 时定稿。err 非 nil 时不再发射任何事件或 Done。
type chatStreamAcc struct {
	tools     map[int]*chatStreamTool    // 各 index 当前活跃的拼装器
	byID      map[string]*chatStreamTool // 非空 id 到拼装器的索引，兼容复用 index 的流式分片
	order     []*chatStreamTool          // 按首次出现顺序保存全部待定稿调用
	usage     Usage
	usageSeen bool
	stop      string
	err       error
}

type chatStreamTool struct {
	id, name string
	args     strings.Builder
}

func newChatStreamAcc() *chatStreamAcc {
	return &chatStreamAcc{
		tools: map[int]*chatStreamTool{},
		byID:  map[string]*chatStreamTool{},
	}
}

// parseFinishReason 规范化 finish_reason：只接受非空 JSON 字符串，
// 忽略 nil、空串、纯空白及非字符串值（如 0、{}），防止中途提前冲刷半截工具调用。
func parseFinishReason(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// consume 翻译一个 chunk:usage → Usage 事件;delta.content → TextDelta;
// delta.tool_calls → 按 index/id 拼装;非空 finish_reason → 定稿已拼装的 tool_calls。
func (a *chatStreamAcc) consume(c chatStreamChunk) []StreamEvent {
	if a.err != nil {
		return nil
	}
	var out []StreamEvent
	if c.Usage != nil {
		a.usage = c.Usage.counts()
		a.usageSeen = true
		out = append(out, StreamEvent{Kind: EventUsage, Usage: a.usage})
	}
	if len(c.Choices) > 0 {
		ch := c.Choices[0]
		// DeepSeek / GLM / OpenRouter 等 OpenAI 兼容推理端点通过 reasoning_content 或 reasoning 流式返回思考增量；
		// 宽容解析 string / parts 数组，忽略未知对象形状，绝不因非字符串推理字段丢弃整条 SSE chunk。
		if reasoning := extractChatText(ch.Delta.ReasoningContent); reasoning != "" {
			out = append(out, StreamEvent{Kind: EventThinkingDelta, Text: reasoning})
		} else if reasoning := extractChatText(ch.Delta.Reasoning); reasoning != "" {
			out = append(out, StreamEvent{Kind: EventThinkingDelta, Text: reasoning})
		}
		if txt := extractChatText(ch.Delta.Content); txt != "" {
			out = append(out, StreamEvent{Kind: EventTextDelta, Text: txt})
		}
		for _, tc := range ch.Delta.ToolCalls {
			t := a.toolFor(tc.Index, tc.ID)
			if tc.Function.Name != "" {
				// 兼容三种端点习惯：仅首块发全名、重复回显全名（不重复拼接）、分片发送函数名（安全追加）。
				if t.name == "" {
					t.name = tc.Function.Name
				} else if tc.Function.Name != t.name {
					t.name += tc.Function.Name
				}
			}
			t.args.WriteString(tc.Function.Arguments)
		}
		if reason := parseFinishReason(ch.FinishReason); reason != "" {
			a.stop = reason
			out = append(out, a.flushTools()...)
		}
	}
	return out
}

// toolFor 取(或建)对应的工具拼装器，按首次出现顺序记录。
// 当端点省略或复用同一 index（常见为 0）却携带不同非空 id 时，分配新槽位而非把两个调用的参数拼坏。
func (a *chatStreamAcc) toolFor(idx int, id string) *chatStreamTool {
	if id != "" {
		if t, ok := a.byID[id]; ok {
			a.tools[idx] = t
			return t
		}
	}
	if t, ok := a.tools[idx]; ok {
		if id == "" || t.id == "" || t.id == id {
			if t.id == "" && id != "" {
				t.id = id
				a.byID[id] = t
			}
			return t
		}
	}
	t := &chatStreamTool{id: id}
	a.tools[idx] = t
	if id != "" {
		a.byID[id] = t
	}
	a.order = append(a.order, t)
	return t
}

// flushTools 定稿已拼装的 tool_calls:参数 JSON 解析(坏参数 → EventError,
// 与非流式 Generate 的严格语义一致);定稿后清空拼装器。err 置位 → finish 不发 Done。
func (a *chatStreamAcc) flushTools() []StreamEvent {
	var out []StreamEvent
	for _, t := range a.order {
		input := map[string]any{}
		if raw := strings.TrimSpace(t.args.String()); raw != "" {
			if err := json.Unmarshal([]byte(raw), &input); err != nil {
				a.err = fmt.Errorf("openai-compat: tool_call %s 参数不是合法 JSON: %w", t.id, err)
				out = append(out, StreamEvent{Kind: EventError, Err: a.err})
				a.tools = map[int]*chatStreamTool{}
				a.byID = map[string]*chatStreamTool{}
				a.order = nil
				return out
			}
		}
		out = append(out, StreamEvent{Kind: EventToolCall, Call: ToolCall{ID: t.id, Name: t.name, Input: input}})
	}
	a.tools = map[int]*chatStreamTool{}
	a.byID = map[string]*chatStreamTool{}
	a.order = nil
	return out
}

// finish 在 [DONE]/EOF 后调用:补发未定稿的 tool_calls + Done;
// err 置位时不再发射任何事件或 Done(Error 后无 Done 契约)。
func (a *chatStreamAcc) finish() []StreamEvent {
	if a.err != nil {
		return nil
	}
	out := a.flushTools()
	if a.err != nil {
		return out
	}
	return append(out, StreamEvent{Kind: EventDone, StopReason: a.stop})
}
