package sessions

import (
	"strings"
	"testing"
)

// ReadPaths(#20):read-before-edit 的状态来自会话事件流——重放历史,
// 收全部 read_file 工具调用的 path 参数。resume 场景靠它继承"读过"状态。
func TestReadPathsCollectsReadFileCalls(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"session_meta","cwd":"/p","started_at":"2026-11-16T15:30:00+08:00","profile":"default","model":"m"}`,
		`{"type":"message","message":{"role":"user","blocks":[{"type":"text","text":"看下代码"}]}}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c1","name":"read_file","input":{"path":"a.txt"}}]}}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c2","name":"write_file","input":{"path":"w.txt"}}]}}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c3","name":"read_file","input":{"path":"b.txt"}}]}}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c4","name":"read_file","input":{}}]}}`,
	}, "\n")

	reads, err := ReadPaths(strings.NewReader(stream))
	if err != nil {
		t.Fatalf("ReadPaths: %v", err)
	}
	if !reads["a.txt"] || !reads["b.txt"] {
		t.Fatalf("应收集全部 read_file 的 path, got %v", reads)
	}
	if len(reads) != 2 {
		t.Fatalf("write_file 与缺 path 的调用不算, got %v", reads)
	}
}

// compact 之后模型看不见的历史不再算"读过":resume 后重新 read 才能动手,
// 拒绝文案会指路——这是正确行为,不是状态丢失。
func TestReadPathsDropsCompactedReads(t *testing.T) {
	stream := strings.Join([]string{
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c1","name":"read_file","input":{"path":"old.txt"}}]}}`,
		`{"type":"compact","replaced":{"from":0,"to":1},"messages":[{"role":"user","blocks":[{"type":"text","text":"(摘要)此前读过 old.txt"}]}]}`,
		`{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_call","id":"c2","name":"read_file","input":{"path":"new.txt"}}]}}`,
	}, "\n")

	reads, err := ReadPaths(strings.NewReader(stream))
	if err != nil {
		t.Fatalf("ReadPaths: %v", err)
	}
	if reads["old.txt"] || !reads["new.txt"] {
		t.Fatalf("compact 已替换的历史不算读过, got %v", reads)
	}
}

// 事件流损坏显式报错,绝不静默吞(与 Replay 同一口径)。
func TestReadPathsCorruptStreamErrors(t *testing.T) {
	if _, err := ReadPaths(strings.NewReader("不是 JSON\n")); err == nil {
		t.Fatalf("损坏事件流应报错")
	}
}
