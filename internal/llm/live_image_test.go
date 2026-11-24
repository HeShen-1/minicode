package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"
)

const liveTimeout = 120 * time.Second

func encodeForTest(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// 真机识图冒烟(#64):env 指向真实端点才跑,否则 Skip。
//
//	MINICODE_LIVE_ANTHROPIC_BASE / MINICODE_LIVE_MODEL + ANTHROPIC_AUTH_TOKEN → anthropic 协议
//	MINICODE_LIVE_OPENAI_BASE / MINICODE_LIVE_MODEL(可选 MINICODE_LIVE_OPENAI_KEY)→ openai-compat 协议
//
// 图片是一张用 basicfont 画的 "MINICODE 7391" 文字图:模型能回出数字即证明图真的到了模型。
func liveTestImage(t *testing.T) []byte {
	t.Helper()
	const w, h = 320, 80
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	// 不引字体依赖:用可数色块(3 个红方块)代替文字,问题改成「几个红色方块」。
	for i := 0; i < 3; i++ {
		x0 := 40 + i*90
		draw.Draw(img, image.Rect(x0, 20, x0+50, 60), image.NewUniform(color.RGBA{255, 0, 0, 255}), image.Point{}, draw.Src)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func liveAnswer(t *testing.T, m LanguageModel, b64 string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	defer cancel()
	res, err := m.Generate(ctx, "你是识图助手,只回答数字,不要解释。", nil, []Message{{Role: "user", Blocks: []Block{
		{Type: BlockText, Text: "这张图里有几个红色方块?只回答数字。"},
		{Type: BlockImage, Image: &ImageData{MIME: "image/png", Base64: b64, Width: 320, Height: 80, Name: "blocks.png"}},
	}}}, map[string]any{"max_tokens": 50})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	return res.Text
}

func TestLiveAnthropicImage(t *testing.T) {
	base, model := os.Getenv("MINICODE_LIVE_ANTHROPIC_BASE"), os.Getenv("MINICODE_LIVE_MODEL")
	if base == "" || model == "" || os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		t.Skip("set MINICODE_LIVE_ANTHROPIC_BASE / MINICODE_LIVE_MODEL / ANTHROPIC_AUTH_TOKEN to run")
	}
	out := liveAnswer(t, NewAnthropicWithBaseURL(model, base), encodeForTest(liveTestImage(t)))
	if !strings.Contains(out, "3") {
		t.Fatalf("model should see 3 red blocks, got %q", out)
	}
	t.Logf("anthropic/%s answered: %q", model, out)
}

func TestLiveOpenAICompatImage(t *testing.T) {
	base, model := os.Getenv("MINICODE_LIVE_OPENAI_BASE"), os.Getenv("MINICODE_LIVE_MODEL")
	if base == "" || model == "" {
		t.Skip("set MINICODE_LIVE_OPENAI_BASE / MINICODE_LIVE_MODEL to run")
	}
	t.Setenv("MINICODE_LIVE_KEY", os.Getenv("MINICODE_LIVE_OPENAI_KEY"))
	m := NewOpenAICompat(model, base, "MINICODE_LIVE_KEY")
	out := liveAnswer(t, m, encodeForTest(liveTestImage(t)))
	if !strings.Contains(out, "3") {
		t.Fatalf("model should see 3 red blocks, got %q", out)
	}
	t.Logf("openai-compat/%s answered: %q", model, out)
}

// tool_result 内嵌图(read_file 读图的真实形状):两家都必须让模型看到图。
func liveToolHistory(b64 string) []Message {
	return []Message{
		{Role: "user", Blocks: []Block{{Type: BlockText, Text: "读 blocks.png,告诉我里面有几个红色方块。只回答数字。"}}},
		{Role: "assistant", Blocks: []Block{{Type: BlockToolCall, ID: "call_img", Name: "read_file", Input: map[string]any{"path": "blocks.png"}}}},
		{Role: "user", Blocks: []Block{
			{Type: BlockToolResult, ID: "call_img", Text: "[image: blocks.png 320x80]"},
			{Type: BlockImage, ID: "call_img", Text: "[image: blocks.png 320x80]", Image: &ImageData{MIME: "image/png", Base64: b64, Width: 320, Height: 80, Name: "blocks.png"}},
		}},
	}
}

func liveToolAnswer(t *testing.T, m LanguageModel, b64 string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	defer cancel()
	res, err := m.Generate(ctx, "你是识图助手,只回答数字,不要解释。", nil, liveToolHistory(b64), map[string]any{"max_tokens": 50})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	return res.Text
}

func TestLiveAnthropicToolResultImage(t *testing.T) {
	base, model := os.Getenv("MINICODE_LIVE_ANTHROPIC_BASE"), os.Getenv("MINICODE_LIVE_MODEL")
	if base == "" || model == "" || os.Getenv("ANTHROPIC_AUTH_TOKEN") == "" {
		t.Skip("set MINICODE_LIVE_ANTHROPIC_BASE / MINICODE_LIVE_MODEL / ANTHROPIC_AUTH_TOKEN to run")
	}
	out := liveToolAnswer(t, NewAnthropicWithBaseURL(model, base), encodeForTest(liveTestImage(t)))
	if !strings.Contains(out, "3") {
		t.Fatalf("model should see 3 red blocks via tool_result image, got %q", out)
	}
	t.Logf("anthropic/%s tool_result image answered: %q", model, out)
}

func TestLiveOpenAICompatToolResultImage(t *testing.T) {
	base, model := os.Getenv("MINICODE_LIVE_OPENAI_BASE"), os.Getenv("MINICODE_LIVE_MODEL")
	if base == "" || model == "" {
		t.Skip("set MINICODE_LIVE_OPENAI_BASE / MINICODE_LIVE_MODEL to run")
	}
	t.Setenv("MINICODE_LIVE_KEY", os.Getenv("MINICODE_LIVE_OPENAI_KEY"))
	out := liveToolAnswer(t, NewOpenAICompat(model, base, "MINICODE_LIVE_KEY"), encodeForTest(liveTestImage(t)))
	if !strings.Contains(out, "3") {
		t.Fatalf("model should see 3 red blocks via user-image-after-tool, got %q", out)
	}
	t.Logf("openai-compat/%s tool_result image answered: %q", model, out)
}
