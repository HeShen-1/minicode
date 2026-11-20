package sessions

import (
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/todos"
)

// #47:todo 事件落盘(jq 可读)且重放恢复最后一份;旧文件无该事件返回空。
func TestTodoEventRoundTrip(t *testing.T) {
	stream := jsonl(
		`{"type":"session_meta","ts":"2026-11-20T00:00:00Z","cwd":"/tmp","started_at":"2026-11-20T00:00:00Z","profile":"default","model":"m"}`,
		`{"type":"todo","ts":"2026-11-20T00:00:01Z","todo_items":[{"content":"a","status":"done"},{"content":"b","status":"in_progress"}]}`,
		`{"type":"todo","ts":"2026-11-20T00:00:02Z","todo_items":[{"content":"c","status":"pending"}]}`,
	)
	got, err := TodoState(strings.NewReader(stream))
	if err != nil {
		t.Fatalf("TodoState: %v", err)
	}
	if len(got) != 1 || got[0].Content != "c" || got[0].Status != todos.Pending {
		t.Fatalf("最后一份 todo 不对: %+v", got)
	}
	legacy := jsonl(`{"type":"session_meta","ts":"2026-11-19T00:00:00Z"}`)
	if got, err := TodoState(strings.NewReader(legacy)); err != nil || len(got) != 0 {
		t.Fatalf("旧文件兼容: got %+v err=%v", got, err)
	}
}
