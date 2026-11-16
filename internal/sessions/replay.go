package sessions

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"

	"github.com/HeShen-1/mini-agent/internal/llm"
)

// Replay 是 resume 的纯函数核心(seam 4,#14):事件流 → []llm.Message。
// message 事件原样进历史(写入端就是 IR 内嵌,unmarshal 即得,零转换层);
// compact 事件按 [from,to) 切片拼接替换消息;其余事件(session_meta /
// turn_start / turn_end)对历史无贡献,跳过。文件里任何工具调用都不会在这里
// 执行——重放只重建对话,副作用永远来自磁盘上已发生的现实。
func Replay(r io.Reader) ([]llm.Message, error) {
	var msgs []llm.Message
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024) // write_file 的消息行可以很大
	line := 0
	for sc.Scan() {
		line++
		var ev event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			return nil, fmt.Errorf("第 %d 行不是合法事件: %w", line, err)
		}
		switch ev.Type {
		case "message":
			if ev.Message == nil {
				return nil, fmt.Errorf("第 %d 行 message 事件缺载荷", line)
			}
			msgs = append(msgs, *ev.Message)
		case "compact":
			spliced, err := splice(msgs, ev)
			if err != nil {
				return nil, fmt.Errorf("第 %d 行 compact 事件: %w", line, err)
			}
			msgs = spliced
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("读事件流: %w", err)
	}
	return msgs, nil
}

// splice 把 compact 事件落实为历史替换:msgs[:from] + replacement + msgs[to:]。
// 范围越界 = 文件损坏,显式报错绝不静默吞。
func splice(msgs []llm.Message, ev event) ([]llm.Message, error) {
	if ev.Replaced == nil {
		return nil, fmt.Errorf("缺 replaced 范围")
	}
	from, to := ev.Replaced.From, ev.Replaced.To
	if from < 0 || to < from || to > len(msgs) {
		return nil, fmt.Errorf("范围 [%d,%d) 越界(当前历史 %d 条)", from, to, len(msgs))
	}
	out := make([]llm.Message, 0, from+len(ev.Messages)+len(msgs)-to)
	out = append(out, msgs[:from]...)
	out = append(out, ev.Messages...)
	out = append(out, msgs[to:]...)
	return out, nil
}
