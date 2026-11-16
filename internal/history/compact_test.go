package history

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/config"
	"github.com/HeShen-1/mini-agent/internal/llm"
)

// fakeModel 不打 API:固定返回摘要文本,让 compaction 逻辑可单测。
type fakeModel struct {
	text string
	fail bool
}

func (f fakeModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message) (llm.Result, error) {
	if f.fail {
		return llm.Result{}, errors.New("boom")
	}
	return llm.Result{Text: f.text}, nil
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
	MaybeCompact(context.Background(), fakeModel{text: "摘要正文"}, &msgs, io.Discard)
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
	MaybeCompact(context.Background(), fakeModel{fail: true}, &msgs, io.Discard)
	if len(msgs) != before {
		t.Fatalf("failure must keep original history, got %d messages", len(msgs))
	}
}

func TestMaybeCompactSkipsSmallHistory(t *testing.T) {
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "小历史"}}}}
	MaybeCompact(context.Background(), fakeModel{}, &msgs, io.Discard)
	if len(msgs) != 1 {
		t.Fatalf("small history should be untouched, got %d messages", len(msgs))
	}
}

var _ = config.CompactThresholdChars // 引用锚:阈值与包内判定一致
