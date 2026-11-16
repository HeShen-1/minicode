package sessions

import (
	"reflect"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/llm"
)

// jsonl 把多行事件拼成 JSONL 流。
func jsonl(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// 重放 = 逐事件重建 []llm.Message:message 事件原样进历史,
// session_meta / turn_start / turn_end 跳过,与原会话逐字节一致(零 IR 转换)。
func TestReplayRebuildsMessagesSkippingNonMessageEvents(t *testing.T) {
	q := llm.Message{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "sample.txt 里有什么?"}}}
	call := llm.Message{Role: "assistant", Blocks: []llm.Block{
		{Type: llm.BlockToolCall, ID: "call_1", Name: "read_file", Input: map[string]any{"path": "sample.txt"}},
	}}
	result := llm.Message{Role: "user", Blocks: []llm.Block{
		{Type: llm.BlockToolResult, ID: "call_1", Text: "hello"},
	}}
	answer := llm.Message{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "内容是 hello"}}}

	stream := jsonl(
		`{"type":"session_meta","ts":"2026-11-16T15:30:45+08:00","cwd":"/tmp/proj","started_at":"2026-11-16T15:30:45+08:00","profile":"default","model":"glm-5.3-flash"}`,
		`{"type":"turn_start","ts":"2026-11-16T15:30:46+08:00","turn":1}`,
		`{"type":"message","ts":"2026-11-16T15:30:46+08:00","message":{"role":"user","blocks":[{"type":"text","text":"sample.txt 里有什么?"}]}}`,
		`{"type":"message","ts":"2026-11-16T15:30:47+08:00","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"call_1","name":"read_file","input":{"path":"sample.txt"}}]}}`,
		`{"type":"message","ts":"2026-11-16T15:30:48+08:00","message":{"role":"user","blocks":[{"type":"tool_result","id":"call_1","text":"hello"}]}}`,
		`{"type":"turn_end","ts":"2026-11-16T15:30:48+08:00","turn":1,"usage":{"input":120,"output":30}}`,
		`{"type":"message","ts":"2026-11-16T15:30:49+08:00","message":{"role":"assistant","blocks":[{"type":"text","text":"内容是 hello"}]}}`,
	)
	got, err := Replay(strings.NewReader(stream))
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	want := []llm.Message{q, call, result, answer}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("replay mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestReplayEmptyStream(t *testing.T) {
	got, err := Replay(strings.NewReader(""))
	if err != nil {
		t.Fatalf("empty stream must not error, got %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("empty stream must give no messages, got %d", len(got))
	}
}
