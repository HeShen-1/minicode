package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// #64:图片块在两条协议里的落位。anthropic:user image 块、tool_result 内嵌 image;
// openai-compat:user content 变 parts 数组、tool 附属图挪进紧随的 user 消息。
// 纯文本历史的请求形状必须逐字节不变——这里用 raw body 断言关键字段。

func imgBlock(id string) Block {
	return Block{Type: BlockImage, ID: id, Image: &ImageData{
		MIME: "image/png", Base64: "AAAA", Width: 3, Height: 2, Name: "a.png",
	}}
}

func TestAnthropicUserImageBlock(t *testing.T) {
	var raw []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_t","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],
			"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer srv.Close()
	m := NewAnthropicWithBaseURL("glm", srv.URL)
	msgs := []Message{{Role: "user", Blocks: []Block{
		{Type: BlockText, Text: "看图"},
		imgBlock(""),
	}}}
	if _, err := m.Generate(context.Background(), "", nil, msgs, nil); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []struct {
			Role    string `json:"role"`
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source *struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      string `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("body: %s", raw)
	}
	c := body.Messages[0].Content
	if len(c) != 2 || c[0].Type != "text" || c[1].Type != "image" {
		t.Fatalf("want [text,image], got %s", raw)
	}
	if c[1].Source == nil || c[1].Source.Type != "base64" || c[1].Source.MediaType != "image/png" || c[1].Source.Data != "AAAA" {
		t.Fatalf("image source wrong: %+v", c[1].Source)
	}
}

func TestAnthropicToolResultEmbedsAttachedImage(t *testing.T) {
	var raw []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_t","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],
			"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer srv.Close()
	m := NewAnthropicWithBaseURL("glm", srv.URL)
	msgs := []Message{
		{Role: "assistant", Blocks: []Block{{Type: BlockToolCall, ID: "call_9", Name: "read_file", Input: map[string]any{"path": "a.png"}}}},
		{Role: "user", Blocks: []Block{
			{Type: BlockToolResult, ID: "call_9", Text: "[image: a.png 3x2]"},
			imgBlock("call_9"),
		}},
	}
	if _, err := m.Generate(context.Background(), "", nil, msgs, nil); err != nil {
		t.Fatal(err)
	}
	var body struct {
		Messages []struct {
			Content []struct {
				Type      string `json:"type"`
				ToolUseID string `json:"tool_use_id"`
				Content   []struct {
					Type   string `json:"type"`
					Text   string `json:"text"`
					Source *struct {
						Data string `json:"data"`
					} `json:"source"`
				} `json:"content"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("body: %s", raw)
	}
	u := body.Messages[1].Content
	if len(u) != 1 || u[0].Type != "tool_result" {
		t.Fatalf("附属图不得成为独立块, want 单个 tool_result, got %s", raw)
	}
	if len(u[0].Content) != 2 || u[0].Content[0].Type != "text" || u[0].Content[1].Type != "image" {
		t.Fatalf("tool_result content 应为 [text,image], got %s", raw)
	}
	if u[0].Content[1].Source.Data != "AAAA" || u[0].ToolUseID != "call_9" {
		t.Fatalf("embedded image wrong: %+v", u[0])
	}
	// is_error 仍照旧透传
	raw = nil
	msgs[1].Blocks[0].IsError = true
	if _, err := m.Generate(context.Background(), "", nil, msgs, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"is_error":true`) {
		t.Fatalf("is_error=true 应透传, got %s", raw)
	}
}

func TestOpenAICompatImageParts(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	m := NewOpenAICompat("deepseek-chat", srv.URL, "")
	msgs := []Message{
		{Role: "user", Blocks: []Block{{Type: BlockText, Text: "看图"}, imgBlock("")}},
		{Role: "assistant", Blocks: []Block{{Type: BlockToolCall, ID: "c1", Name: "read_file", Input: map[string]any{"path": "b.png"}}}},
		{Role: "user", Blocks: []Block{{Type: BlockToolResult, ID: "c1", Text: "[image: b.png]"}, imgBlock("c1")}},
	}
	if _, err := m.Generate(context.Background(), "sys", nil, msgs, nil); err != nil {
		t.Fatal(err)
	}
	list, _ := cap.Body["messages"].([]any)
	if len(list) != 5 { // system + user(parts) + assistant + tool + user(image parts)
		t.Fatalf("want 5 messages, got %d: %v", len(list), list)
	}
	sys, _ := list[0].(map[string]any)
	if sys["content"] != "sys" {
		t.Fatalf("纯文本 system 仍是字符串, got %v (%T)", sys["content"], sys["content"])
	}
	u1, _ := list[1].(map[string]any)
	parts, _ := u1["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("user 含图 → parts 数组 2 项, got %v", u1["content"])
	}
	p0, _ := parts[0].(map[string]any)
	p1, _ := parts[1].(map[string]any)
	if p0["type"] != "text" || p0["text"] != "看图" {
		t.Fatalf("part0 wrong: %v", p0)
	}
	if p1["type"] != "image_url" {
		t.Fatalf("part1 want image_url, got %v", p1)
	}
	iu, _ := p1["image_url"].(map[string]any)
	if iu["url"] != "data:image/png;base64,AAAA" {
		t.Fatalf("image_url 应为 data URL, got %v", iu)
	}
	tool, _ := list[3].(map[string]any)
	if tool["role"] != "tool" || tool["content"] != "[image: b.png]" {
		t.Fatalf("tool 消息仍纯文本占位, got %v", tool)
	}
	u2, _ := list[4].(map[string]any)
	parts2, _ := u2["content"].([]any)
	if u2["role"] != "user" || len(parts2) != 1 {
		t.Fatalf("tool 附属图应挪进紧随 user 消息, got %v", u2)
	}
	q0, _ := parts2[0].(map[string]any)
	if q0["type"] != "image_url" {
		t.Fatalf("want image_url part, got %v", q0)
	}
}

// 纯文本历史:请求体里 content 仍是 JSON 字符串(字段改 RawMessage 后字节契约不变)。
func TestOpenAICompatPlainTextContentStaysString(t *testing.T) {
	srv, cap := newFakeOpenAI(t, textResponse)
	m := NewOpenAICompat("x", srv.URL, "")
	msgs := []Message{{Role: "user", Blocks: []Block{{Type: BlockText, Text: "hi"}}}}
	if _, err := m.Generate(context.Background(), "", nil, msgs, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cap.Raw, `"content":"hi"`) {
		t.Fatalf("content 应序列化为 JSON 字符串, body=%s", cap.Raw)
	}
}

// IR Block 的 image 载荷 JSON 往返(session JSONL 落盘靠它)。
func TestImageBlockJSONRoundtrip(t *testing.T) {
	b := Block{Type: BlockImage, ID: "c", Image: &ImageData{MIME: "image/jpeg", Base64: "/9j/", Width: 1, Height: 2, Name: "x.jpg"}}
	raw, _ := json.Marshal(b)
	var back Block
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Type != BlockImage || back.ID != "c" || back.Image == nil || back.Image.MIME != "image/jpeg" || back.Image.Base64 != "/9j/" || back.Image.Height != 2 {
		t.Fatalf("roundtrip wrong: %s → %+v", raw, back)
	}
	// 无图块不得多出 image 字段
	plain, _ := json.Marshal(Block{Type: BlockText, Text: "t"})
	if strings.Contains(string(plain), "image") {
		t.Fatalf("text block 不应带 image 键: %s", plain)
	}
}
