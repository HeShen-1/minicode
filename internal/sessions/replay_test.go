package sessions

import (
	"reflect"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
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

// compact 事件携带替换后的消息与被替换范围 [from,to):重放端切片拼接,
// 复原压缩后的历史(spec 测试决议:compact 范围在 seam 4 测)。
func TestReplayAppliesCompactSplice(t *testing.T) {
	stream := jsonl(
		`{"type":"message","message":{"role":"user","blocks":[{"type":"text","text":"q1"}]}}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"text","text":"a1"}]}}`,
		`{"type":"message","message":{"role":"user","blocks":[{"type":"text","text":"q2"}]}}`,
		`{"type":"compact","ts":"2026-11-16T15:40:00+08:00","replaced":{"from":0,"to":2},"messages":[{"role":"user","blocks":[{"type":"text","text":"[之前对话的摘要] 摘要正文"}]},{"role":"assistant","blocks":[{"type":"text","text":"收到,我在这个基础上继续。"}]}]}`,
	)
	got, err := Replay(strings.NewReader(stream))
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	want := []llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "[之前对话的摘要] 摘要正文"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "收到,我在这个基础上继续。"}}},
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "q2"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("compact replay mismatch:\n got %+v\nwant %+v", got, want)
	}
}

// #62 轮边界压缩的 resume:一问之内 compact 替换 [0,keep) 保留尾部回合,
// 之后继续追加 message,再落检查点(条数 = 压缩后的真实条数);重放必须逐条复原。
func TestReplayMidTurnCompactKeepsTailAndCheckpoint(t *testing.T) {
	stream := jsonl(
		`{"type":"message","message":{"role":"user","blocks":[{"type":"text","text":"q"}]}}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c1","name":"read_file","input":{"path":"a"}}]}}`,
		`{"type":"message","message":{"role":"user","blocks":[{"type":"tool_result","id":"c1","text":"A"}]}}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c2","name":"read_file","input":{"path":"b"}}]}}`,
		`{"type":"message","message":{"role":"user","blocks":[{"type":"tool_result","id":"c2","text":"B"}]}}`,
		// 轮边界压缩:摘要替换前 3 条(q + 第 1 回合),保留第 2 回合
		`{"type":"compact","replaced":{"from":0,"to":3},"messages":[{"role":"user","blocks":[{"type":"text","text":"[之前对话的摘要] S"}]},{"role":"assistant","blocks":[{"type":"text","text":"收到,我在这个基础上继续。"}]}]}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"text","text":"答完了"}]}}`,
		`{"type":"rewind","rewind_keep":5}`,
	)
	got, err := Replay(strings.NewReader(stream))
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	want := []llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "[之前对话的摘要] S"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "收到,我在这个基础上继续。"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockToolCall, ID: "c2", Name: "read_file", Input: map[string]any{"path": "b"}}}},
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockToolResult, ID: "c2", Text: "B"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "答完了"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mid-turn compact replay mismatch:\n got %+v\nwant %+v", got, want)
	}
}

// 损坏输入显式报错:resume 拿残缺历史继续聊比直接失败更危险。
func TestReplayRejectsCorruptStreams(t *testing.T) {
	for name, stream := range map[string]string{
		"not json":      "这根本不是 JSON\n",
		"missing field": `{"type":"message"}` + "\n",
		"compact out of range": jsonl(
			`{"type":"message","message":{"role":"user","blocks":[{"type":"text","text":"q"}]}}`,
			`{"type":"compact","replaced":{"from":0,"to":5},"messages":[]}`,
		),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Replay(strings.NewReader(stream)); err == nil {
				t.Fatalf("corrupt stream %q must error, got nil", name)
			}
		})
	}
}
