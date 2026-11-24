package history

import (
	"context"
	"errors"
	"io"
	"iter"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
)

// fakeModel 不打 API:固定返回摘要文本,让 compaction 逻辑可单测。
type fakeModel struct {
	text string
	fail bool
}

func (f fakeModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	if f.fail {
		return llm.Result{}, errors.New("boom")
	}
	return llm.Result{Text: f.text}, nil
}

func (f fakeModel) GenerateStream(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("fakeModel 不支持流式")
}

func bigMessages() []llm.Message {
	msgs := []llm.Message{}
	for i := 0; i < 10; i++ {
		msgs = append(msgs,
			llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: strings.Repeat("问题细节 ", 300)}}},
			llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: strings.Repeat("回答细节 ", 300)}}},
		)
	}
	msgs = append(msgs, llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "最新问题"}}})
	return msgs
}

func TestMaybeCompactCollapsesToThree(t *testing.T) {
	msgs := bigMessages()
	MaybeCompact(context.Background(), fakeModel{text: "摘要正文"}, &msgs, io.Discard, nil)
	if len(msgs) != 3 {
		t.Fatalf("want 3 messages after compact, got %d", len(msgs))
	}
	if got := msgs[2].Blocks[0].Text; got != "最新问题" {
		t.Fatalf("latest user message must survive verbatim, got %q", got)
	}
	if !strings.Contains(msgs[0].Blocks[0].Text, "摘要正文") {
		t.Fatalf("first message should carry the summary, got %q", msgs[0].Blocks[0].Text)
	}
}

func TestMaybeCompactKeepsHistoryOnFailure(t *testing.T) {
	msgs := bigMessages()
	before := len(msgs)
	MaybeCompact(context.Background(), fakeModel{fail: true}, &msgs, io.Discard, nil)
	if len(msgs) != before {
		t.Fatalf("failure must keep original history, got %d messages", len(msgs))
	}
}

func TestMaybeCompactSkipsSmallHistory(t *testing.T) {
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "小历史"}}}}
	MaybeCompact(context.Background(), fakeModel{}, &msgs, io.Discard, nil)
	if len(msgs) != 1 {
		t.Fatalf("small history should be untouched, got %d messages", len(msgs))
	}
}

var _ = config.CompactThresholdChars // 引用锚:阈值与包内判定一致

// fakeSink 记录 compact 事件:历史被替换的位置就是事件发射点。
type fakeSink struct {
	calls int
	from  int
	to    int
	repl  []llm.Message
}

func (s *fakeSink) Compact(from, to int, replacement []llm.Message) {
	s.calls++
	s.from, s.to, s.repl = from, to, replacement
}

// 压缩发生时,compact 事件必须带被替换范围 [0, len-1) 与两条替换消息;
// 压缩没发生(历史小/摘要失败)则不发事件。
func TestMaybeCompactEmitsEventAtReplaceSite(t *testing.T) {
	msgs := bigMessages() // 21 条:20 条旧史 + 最新 1 条
	sink := &fakeSink{}
	MaybeCompact(context.Background(), fakeModel{text: "摘要正文"}, &msgs, io.Discard, sink)
	if sink.calls != 1 {
		t.Fatalf("compaction happened, sink must fire once, got %d", sink.calls)
	}
	if sink.from != 0 || sink.to != 20 {
		t.Fatalf("replaced range must be [0,20) (21 pre-compaction messages), got [%d,%d)", sink.from, sink.to)
	}
	if len(sink.repl) != 2 {
		t.Fatalf("replacement must be the 2 summary messages, got %d", len(sink.repl))
	}
	if !strings.Contains(sink.repl[0].Blocks[0].Text, "摘要正文") {
		t.Fatalf("replacement[0] must carry the summary: %q", sink.repl[0].Blocks[0].Text)
	}

	// 不压缩 → 不发事件
	small := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "小"}}}}
	quiet := &fakeSink{}
	MaybeCompact(context.Background(), fakeModel{text: "x"}, &small, io.Discard, quiet)
	if quiet.calls != 0 {
		t.Fatalf("no compaction → no event, got %d", quiet.calls)
	}

	// 摘要失败 → 历史原样,也不发事件
	failed := bigMessages()
	quietFail := &fakeSink{}
	MaybeCompact(context.Background(), fakeModel{fail: true}, &failed, io.Discard, quietFail)
	if quietFail.calls != 0 {
		t.Fatalf("failed compaction → no event, got %d", quietFail.calls)
	}
}

// #64:图片按视觉 token 估成本,不按 base64 长度;尺寸未知按 1000x1000;封顶 20000。
func TestCompactImageCost(t *testing.T) {
	small := CompactImageCost(&llm.ImageData{Width: 100, Height: 100})
	if small != 100*100/750*4 {
		t.Fatalf("100x100 → %d, got %d", 100*100/750*4, small)
	}
	if unknown := CompactImageCost(&llm.ImageData{}); unknown != 1000*1000/750*4 {
		t.Fatalf("unknown size → %d, got %d", 1000*1000/750*4, unknown)
	}
	if big := CompactImageCost(&llm.ImageData{Width: 4000, Height: 4000}); big != 20000 {
		t.Fatalf("cap 20000, got %d", big)
	}
}

// #64:带图历史计入压缩账本(此前只看文本,满图会话永不压缩)。
// 成本按视觉 token 估:3MB base64 的小图不触发;两张 2000px 大图(各 ~21K 封顶 20K)触发。
func TestMaybeCompactCountsImages(t *testing.T) {
	big := "[image: a.png]"
	mk := func(w, h int) []llm.Message {
		return []llm.Message{
			{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "问"}}},
			{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "答"}}},
			{Role: "user", Blocks: []llm.Block{
				{Type: llm.BlockText, Text: "x"},
				{Type: llm.BlockImage, Text: big, Image: &llm.ImageData{Width: w, Height: h, Base64: strings.Repeat("A", 3_000_000)}},
			}},
		}
	}
	var sb strings.Builder
	msgs := mk(10, 10)
	MaybeCompact(context.Background(), fakeModel{text: "摘要"}, &msgs, &sb, nil)
	if sb.Len() != 0 || len(msgs) != 3 {
		t.Fatalf("小图(即便 base64 3MB)不应触发压缩, out=%q", sb.String())
	}
	sb.Reset()
	msgs = mk(2000, 2000)
	msgs = append(msgs, mk(2000, 2000)[2:]...) // 两张大图 → 2×20000 超阈值
	MaybeCompact(context.Background(), fakeModel{text: "摘要"}, &msgs, &sb, nil)
	if !strings.Contains(sb.String(), "[compact]") {
		t.Fatalf("两张大图应触发压缩, out=%q", sb.String())
	}
}
