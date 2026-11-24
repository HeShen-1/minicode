package agent

import (
	"context"
	"io"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// #64:工具的 RunRich 返回附属 image 块时,loop 把它作为紧跟 tool_result、
// 同 ID 的 BlockImage 写进历史——适配器据此把图内嵌(anthropic)/挪位(openai)。
// 工具行预览仍只拿文本,不受影响。
func TestRunAttachesImageBlocksToToolResult(t *testing.T) {
	img := &llm.ImageData{MIME: "image/png", Base64: "AAAA", Width: 3, Height: 2, Name: "a.png"}
	reg := tools.NewRegistry(tools.Tool{
		Name: "read_file",
		Run: func(context.Context, map[string]any) (string, bool) {
			t.Fatal("RunRich 命中时不应调普通 Run")
			return "", true
		},
		RunRich: func(_ context.Context, in map[string]any) ([]llm.Block, bool) {
			if in["path"] == "a.txt" {
				return nil, false // 非图片回落 Run(这里会 Fatal,故本测试不传 txt)
			}
			return []llm.Block{
				{Type: llm.BlockText, Text: "[image: a.png 3x2]"},
				{Type: llm.BlockImage, Image: img},
			}, false
		},
	})
	chrome := &recordChrome{}
	ag := &Agent{
		Model: &scriptModel{results: []llm.Result{
			{ToolCalls: []llm.ToolCall{{ID: "call_img", Name: "read_file", Input: map[string]any{"path": "a.png"}}}},
			{Text: "看到了"},
		}},
		Tools:  reg,
		Out:    io.Discard,
		Chrome: chrome,
	}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "看图"}}}}
	ag.Run(context.Background(), &msgs)
	user := msgs[2]
	if user.Role != "user" || len(user.Blocks) != 2 {
		t.Fatalf("want user 消息 [tool_result, image], got %+v", user)
	}
	tr, im := user.Blocks[0], user.Blocks[1]
	if tr.Type != llm.BlockToolResult || tr.ID != "call_img" || tr.Text != "[image: a.png 3x2]" {
		t.Fatalf("tool_result wrong: %+v", tr)
	}
	if im.Type != llm.BlockImage || im.ID != "call_img" || im.Image != img {
		t.Fatalf("image block 应回填调用 ID 且原样保留 ImageData, got %+v", im)
	}
	// 工具行预览只拿文本
	if len(chrome.calls) != 1 || chrome.calls[0].name != "read_file" {
		t.Fatalf("chrome calls wrong: %+v", chrome.calls)
	}
}

// 工具无 RunRich:历史形状与此前完全一致(单 tool_result 块)。
func TestRunWithoutRichKeepsHistoryShape(t *testing.T) {
	reg := tools.NewRegistry(tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "ok", false },
	})
	ag := &Agent{
		Model: &scriptModel{results: []llm.Result{{ToolCalls: []llm.ToolCall{{ID: "c", Name: "echo"}}}, {Text: "done"}}},
		Tools: reg,
		Out:   io.Discard,
	}
	msgs := []llm.Message{}
	ag.Run(context.Background(), &msgs)
	if len(msgs) != 3 || len(msgs[1].Blocks) != 1 || msgs[1].Blocks[0].Type != llm.BlockToolResult {
		t.Fatalf("history shape changed: %+v", msgs)
	}
}
