package sessions

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"

	"github.com/HeShen-1/minicode/internal/todos"
)

// TodoState 从事件流派生最后一份 todo 清单(#47):重放 append-only 流,
// 最后一条 todo 事件即当前态。旧文件无该事件 → 空清单(照常工作)。
func TodoState(r io.Reader) ([]todos.Item, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	line := 0
	var last []todos.Item
	for sc.Scan() {
		line++
		var ev event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			return nil, fmt.Errorf("第 %d 行不是合法事件: %w", line, err)
		}
		if ev.Type == "todo" {
			last = ev.TodoItems
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("读事件流: %w", err)
	}
	return last, nil
}
