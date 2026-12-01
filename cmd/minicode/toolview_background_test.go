package main

// 后台结束的证据(#86):命令超时转后台后,后台任务结束才是这张卡的终态。
// 屏上的块、tv.cur、历史记录三处都要换成完成行;否则 Ctrl-O 会把转后台
// 那一行盖回来,记录被淘汰时也会把旧行写回屏。

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

const (
	bgHandoff    = "已转后台任务 #3(命令仍在运行,稍后用 task_output id=3 读取结果;状态见 list_background_tasks)"
	bgCompletion = "  ✔ bash(npm run dev) → 后台 #3 完成 → exit 0 · 95.0s"
)

// blockRaw 按块 ID 找块的原始行。
func blockRaw(f *altFixture, id blockID) string {
	for _, b := range f.tr.blocks {
		if b.id == id {
			return tui.Strip(b.raw)
		}
	}
	return ""
}

// 转后台的常规顺序:Start → Output(转后台文案)→ Finish(转后台预览)→
// 后台结束。结束前 cur 还停在这张卡上。
func startHandoff(t *testing.T, out string) (*altFixture, *toolView, blockID) {
	t.Helper()
	f := newAltFixture(t)
	tv := newToolView(f.tr, func() int { return 80 }, t.TempDir())
	input := map[string]any{"command": "npm run dev"}
	tv.Start("bash", input)
	tv.Output("bash", out)
	tv.Finish("bash", input, bgHandoff, false, 30*time.Second)
	var id blockID
	for _, b := range f.tr.blocks {
		if strings.Contains(tui.Strip(b.raw), "bash(") {
			id = b.id
		}
	}
	if !strings.Contains(blockRaw(f, id), "已转后台") {
		t.Fatalf("前置:卡应停在转后台行, got %q", blockRaw(f, id))
	}
	return f, tv, id
}

func TestFinishBackgroundCurSettlesAndToggleKeepsCompletion(t *testing.T) {
	withTheme(t, theme.Spectrum())
	f, tv, id := startHandoff(t, "server line 1\nserver line 2\nserver line 3\n")
	tv.FinishBackground(id, "bash", map[string]any{"command": "npm run dev"}, "后台 #3 完成 → exit 0", 0, 95*time.Second)

	if got := blockRaw(f, id); got != bgCompletion+" ▸" {
		t.Fatalf("后台结束后块应是完成行, got %q", got)
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 {
		t.Fatalf("历史应恰有一条, got %d", len(blocks))
	}
	if got := tui.Strip(blocks[0].base); got != bgCompletion {
		t.Fatalf("历史记录的完成行应跟着换, got %q", got)
	}
	if j := strings.Join(blocks[0].Details, "\n"); !strings.Contains(j, "server line 1") || !strings.Contains(j, "server line 3") {
		t.Fatalf("明细不应因收口丢失, got %q", j)
	}
	if tv.isRunningBlock(id) {
		t.Fatal("后台结束后卡不应再算运行中")
	}
	// settleHistoryLocked 按行长差同步 size 与 histBytes:账目必须仍对得上。
	tv.mu.Lock()
	sum := 0
	for _, h := range tv.history {
		sum += h.size
	}
	got, want := tv.histBytes, sum
	tv.mu.Unlock()
	if got != want {
		t.Fatalf("histBytes 应等于各条 size 之和, got %d / %d", got, want)
	}

	// #86:Toggle 重画必须用完成行,不能把转后台那一行盖回来。
	tv.Toggle()
	if got := blockRaw(f, id); !strings.HasSuffix(got, "▾") || !strings.HasPrefix(got, bgCompletion) || strings.Contains(got, "已转后台") {
		t.Fatalf("展开后应是完成行 + ▾, got %q", got)
	}
	if len(f.tr.blocks) != 4 {
		t.Fatalf("展开后应 1 + 3 块, got %d", len(f.tr.blocks))
	}
	var all strings.Builder
	for _, b := range f.tr.blocks {
		all.WriteString(tui.Strip(b.raw))
		all.WriteString("\n")
	}
	if !strings.Contains(all.String(), "server line 2") {
		t.Fatalf("明细块应含输出, got %q", all.String())
	}
	tv.Toggle()
	if got := blockRaw(f, id); !strings.HasSuffix(got, "▸") || !strings.HasPrefix(got, bgCompletion) {
		t.Fatalf("收起后应是完成行 + ▸, got %q", got)
	}
	if len(f.tr.blocks) != 1 {
		t.Fatalf("收起后应回到一块, got %d", len(f.tr.blocks))
	}

	// 退出码非 0:同一张卡收口成失败态。
	f2, tv2, id2 := startHandoff(t, "server line 1\n")
	tv2.FinishBackground(id2, "bash", map[string]any{"command": "npm run dev"}, "后台 #3 完成 → exit 1", 1, 95*time.Second)
	if got := blockRaw(f2, id2); !strings.HasPrefix(got, "  "+statusTheme.ToolGlyphErr+" bash(npm run dev) → 后台 #3 完成 → exit 1 · 95.0s") {
		t.Fatalf("exit 1 应收口成失败行, got %q", got)
	}
}

// cur 已换到下一个工具:只能按块 ID 收口,历史记录同样要换。
func TestFinishBackgroundSettlesHistoryWhenToolMovedOn(t *testing.T) {
	withTheme(t, theme.Spectrum())
	f, tv, id := startHandoff(t, "server line 1\nserver line 2\n")
	tv.Start("grep", map[string]any{"pattern": "x"})
	tv.FinishBackground(id, "bash", map[string]any{"command": "npm run dev"}, "后台 #3 完成 → exit 0", 0, 95*time.Second)

	if got := blockRaw(f, id); got != bgCompletion+" ▸" {
		t.Fatalf("cur 已换人,块仍应换成完成行 + ▸, got %q", got)
	}
	if got := tui.Strip(tv.history[0].base); got != bgCompletion {
		t.Fatalf("历史记录的完成行应跟着换, got %q", got)
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 || !strings.Contains(strings.Join(blocks[0].Details, "\n"), "server line 2") {
		t.Fatalf("明细不应因收口改变, got %+v", blocks)
	}

	// 记录被淘汰:收回箭头时写回的必须是完成行,不是转后台行。
	for i := range toolHistoryMax {
		input := map[string]any{"pattern": fmt.Sprintf("p%d", i)}
		tv.Start("grep", input)
		tv.Output("grep", fmt.Sprintf("hit-%d\n", i))
		tv.Finish("grep", input, fmt.Sprintf("hit-%d", i), false, time.Millisecond)
	}
	if got := blockRaw(f, id); got != bgCompletion {
		t.Fatalf("记录淘汰后应是完成行且无箭头, got %q", got)
	}
}

// Finish 没跑过(并发边角):没有历史记录,后台结束仍要把卡收口;耗时 0
// 要给正值,否则卡看着还在跑。
func TestFinishBackgroundWithoutFinishClosesCard(t *testing.T) {
	withTheme(t, theme.Spectrum())
	f := newAltFixture(t)
	tv := newToolView(f.tr, func() int { return 80 }, t.TempDir())
	input := map[string]any{"command": "npm run dev"}
	tv.Start("bash", input)
	tv.Output("bash", "server line 1\n")
	var id blockID
	for _, b := range f.tr.blocks {
		id = b.id
	}
	tv.FinishBackground(id, "bash", input, "后台 #3 完成 → exit 0", 0, 0)

	const want = "  ✔ bash(npm run dev) → 后台 #3 完成 → exit 0 · <1ms"
	if got := blockRaw(f, id); got != want+" ▸" {
		t.Fatalf("耗时 0 应钳成 1ns 并收口, got %q", got)
	}
	if tv.isRunningBlock(id) {
		t.Fatal("后台结束后卡不应再算运行中")
	}
	blocks := tv.ToolBlocks()
	if len(blocks) != 1 || tui.Strip(blocks[0].base) != want {
		t.Fatalf("应补一条完成记录, got %+v", blocks)
	}
	tv.Toggle()
	if got := blockRaw(f, id); !strings.HasSuffix(got, "▾") || len(f.tr.blocks) != 2 {
		t.Fatalf("应展开成 ▾ + 明细, got %q / %d blocks", got, len(f.tr.blocks))
	}
	tv.Toggle()
	if got := blockRaw(f, id); !strings.HasSuffix(got, "▸") || len(f.tr.blocks) != 1 {
		t.Fatalf("应收起成 ▸, got %q / %d blocks", got, len(f.tr.blocks))
	}

	// 下一次 Start 之后这条记录仍在历史里,回看得到。
	tv.Start("grep", map[string]any{"pattern": "x"})
	for _, b := range tv.ToolBlocks() {
		if b.ID != id {
			continue
		}
		if len(b.Details) == 0 || tui.Strip(b.base) != want {
			t.Fatalf("cur 换人后记录应仍在, got %+v", b)
		}
		return
	}
	t.Fatalf("cur 换人后历史里应仍有块 %d 的记录", id)
}
