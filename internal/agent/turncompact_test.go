package agent

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// turnCompactorfake 记录每轮压缩器被调到的时刻(历史条数)并按剧本决定是否
// 「压缩」(把历史砍成 2 条,模拟摘要 + ack);不打 API。
type turnCompactorFake struct {
	calls  []int // 每次调用时收到的历史条数
	fireOn map[int]bool
}

func (c *turnCompactorFake) CompactAtTurnStart(_ context.Context, _ llm.LanguageModel, msgs *[]llm.Message, out io.Writer) bool {
	c.calls = append(c.calls, len(*msgs))
	if !c.fireOn[len(*msgs)] {
		return false
	}
	*msgs = []llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "摘要"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "ack"}}},
	}
	fmt.Fprint(out, "  [compact] 轮边界压缩\n")
	return true
}

// 轮边界触发:第 2 轮模型调用前历史被压到 2 条,Compacted 置位;流式与非流式一致。
func TestTurnCompactionFiresBeforeModelCall(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			m := &loopTestModel{}
			for i := 0; i < 3; i++ {
				m.add(toolTurn(fmt.Sprintf("c%d", i), "echo", map[string]any{"i": i}))
			}
			r, ev := textTurn("完成")
			m.add(r, ev)
			runs := 0
			// 第 1 轮开头 1 条(对话边界,不归轮边界压缩);第 2 轮开头 3 条、第 3 轮开头 4 条 → 各压到 2
			fake := &turnCompactorFake{fireOn: map[int]bool{3: true, 4: true}} // 第 2、3 轮开头都压
			var out bytes.Buffer
			ag := &Agent{Model: m, System: "sys", Tools: echoRegistry(&runs), Out: &out, TurnCompactor: fake}
			var res RunResult
			msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "问"}}}}
			if stream {
				res = ag.RunStream(context.Background(), &msgs, &recSink{})
			} else {
				res = ag.Run(context.Background(), &msgs)
			}
			if !res.Compacted || res.LoopDetected || res.Failed || res.Answer != "完成" {
				t.Fatalf("flags: %+v", res)
			}
			// 第 1 轮跳过(turn==1);之后每轮开头各一次,看到的都是「上一轮追加后」的条数
			if want := []int{3, 4, 4}; !slices.Equal(fake.calls, want) {
				t.Fatalf("compactor calls (history lens): got %v, want %v", fake.calls, want)
			}
			// 最后一次压缩后:摘要+ack + 收尾 assistant(文字)= 4 条
			if n := len(msgs); n != 2+1 {
				t.Fatalf("history after loop: got %d messages, want 3", n)
			}
			if msgs[0].Blocks[0].Text != "摘要" {
				t.Fatalf("history must start with the summary, got %+v", msgs[0])
			}
			if !strings.Contains(out.String(), "[compact] 轮边界压缩") {
				t.Fatalf("compaction notice must reach a.Out: %q", out.String())
			}
		})
	}
}

// 不触发时零变化:输出与事件流同「没有压缩器」逐字节相同。
func TestTurnCompactionSilentWhenNotTriggered(t *testing.T) {
	build := func(withCompactor bool) (string, []string, int) {
		m := &loopTestModel{}
		for i := 0; i < 3; i++ {
			m.add(toolTurn(fmt.Sprintf("c%d", i), "echo", map[string]any{"i": i}))
		}
		r, ev := textTurn("完成")
		m.add(r, ev)
		var out bytes.Buffer
		sink := &evRecorder{}
		runs := 0
		ag := &Agent{Model: m, System: "sys", Tools: echoRegistry(&runs), Out: &out, Events: sink}
		if withCompactor {
			ag.TurnCompactor = &turnCompactorFake{} // 从不触发
		}
		res := ag.Run(context.Background(), &[]llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "问"}}}})
		return out.String(), sink.types, len(ag.Tools.Names()) + b2i(res.Compacted)
	}
	onOut, onEv, onFlag := build(true)
	offOut, offEv, offFlag := build(false)
	if onOut != offOut || !slices.Equal(onEv, offEv) || onFlag != offFlag {
		t.Fatalf("must be silent when not triggered:\n on=%q %v %d\noff=%q %v %d", onOut, onEv, onFlag, offOut, offEv, offFlag)
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// 第 1 轮不调压缩器:历史是对话边界(MaybeCompact 的职责),且 keep 区还没成形。
func TestTurnCompactionSkipsFirstTurn(t *testing.T) {
	m := &loopTestModel{}
	r, ev := textTurn("完成")
	m.add(r, ev)
	fake := &turnCompactorFake{fireOn: map[int]bool{1: true}}
	ag := &Agent{Model: m, System: "sys", Tools: tools.NewRegistry(), Out: io.Discard, TurnCompactor: fake}
	res := ag.Run(context.Background(), &[]llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "问"}}}})
	if len(fake.calls) != 0 || res.Compacted {
		t.Fatalf("first turn must not consult the compactor: calls=%v res=%+v", fake.calls, res)
	}
}
