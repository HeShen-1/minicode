package sessions

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"

	"github.com/HeShen-1/minicode/internal/llm"
)

// Replay 是 resume 的纯函数核心(seam 4,#14):事件流 → []llm.Message。
// message 事件原样进历史(写入端就是 IR 内嵌,unmarshal 即得,零转换层);
// compact 事件按 [from,to) 切片拼接替换消息;其余事件(session_meta /
// turn_start / turn_end)对历史无贡献,跳过。文件里任何工具调用都不会在这里
// 执行——重放只重建对话,副作用永远来自磁盘上已发生的现实。
func Replay(r io.Reader) ([]llm.Message, error) {
	var msgs []llm.Message
	keep := -1 // #51:最后一条 rewind 标记的有效消息数;-1 = 从无标记(旧文件照常)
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
		case "rewind": // #51:回退只声明有效前缀,历史行照旧保留在文件里
			keep = ev.RewindKeep
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("读事件流: %w", err)
	}
	if keep >= 0 && keep < len(msgs) { // 最后一条标记决定当前有效历史
		msgs = msgs[:keep]
	}
	return msgs, nil
}

// RewindTotals 从事件流重放累计口径(#51):最后一条 rewind 标记的绝对计数优先,
// 否则把全部 turn_end 求和(旧文件兼容)。undo 后状态行 tokens/turn 据此回退。
func RewindTotals(r io.Reader) (turns, in, out, cacheRead, cacheCreate int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	line := 0
	marked := false
	for sc.Scan() {
		line++
		var ev event
		if e := json.Unmarshal(sc.Bytes(), &ev); e != nil {
			err = fmt.Errorf("第 %d 行不是合法事件: %w", line, e)
			return
		}
		switch {
		case ev.Type == "rewind":
			turns, in, out = ev.RewindTurns, ev.RewindIn, ev.RewindOut
			cacheRead, cacheCreate = ev.RewindCacheRead, ev.RewindCacheCreation
			marked = true
		case !marked && ev.Type == "turn_end" && ev.Usage != nil:
			turns++
			in += ev.Usage.Input
			out += ev.Usage.Output
			cacheRead += ev.Usage.CacheRead
			cacheCreate += ev.Usage.CacheCreation
		}
	}
	if e := sc.Err(); e != nil {
		err = fmt.Errorf("读事件流: %w", e)
	}
	return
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

// ReadPaths 从事件流派生 read-before-edit 状态(#20,纯函数 seam):
// 重放历史,收集全部 read_file 工具调用的 path 参数。--resume 靠它继承
// "该文件读过"的会话状态。compact 已替换掉的历史不算数——resume 后模型
// 看不见的读取就该重新 read(edit_file 的拒绝文案会指路),这是设计不是丢失。
func ReadPaths(r io.Reader) (map[string]bool, error) {
	msgs, err := Replay(r)
	if err != nil {
		return nil, err
	}
	reads := make(map[string]bool)
	for _, m := range msgs {
		for _, b := range m.Blocks {
			if b.Type != llm.BlockToolCall || b.Name != "read_file" {
				continue
			}
			if p, ok := b.Input["path"].(string); ok && p != "" {
				reads[p] = true
			}
		}
	}
	return reads, nil
}
