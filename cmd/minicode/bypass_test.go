package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/theme"
)

// alt-screen 下所有旁路输出都落 transcript 块,预打字只进输入框草稿区(#38)。
// 顺序稳定:转轮块启停后不留残行,正文 / 工具行 / task 行按序落块。
func TestAltBypassOutputsLandInTranscript(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var transBuf, draftBuf bytes.Buffer
	tr := newTranscript(&transBuf, 2, 21)

	// 提交 → 转轮 → 流式正文 → 工具行 → task 进度,全部经同一 trans。
	busy := newAltBusySpinner(tr)
	busy.Start()
	if len(tr.blocks) != 1 || tr.blocks[0].raw != "✦ 思考中…" {
		t.Fatalf("转轮应是一个 transcript 块, got %+v", tr.lines)
	}
	fmt.Fprintln(tr.writer(), "stream body")
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())
	if !tv.Start("grep", map[string]any{"pattern": "x"}) {
		t.Fatal("应启用实时工具行")
	}
	tv.Output("grep", "a.go:1:func main")
	tv.Finish("grep", map[string]any{"pattern": "x"}, "a.go:1:fun", false, time.Millisecond)
	busy.Stop() // 按块删除转轮,不留残行
	taskOut := dynamicWriter{get: func() io.Writer { return tr.writer() }}
	fmt.Fprintln(taskOut, "[task] working")

	raw := strings.Join(tr.lines, "\n")
	if strings.Contains(raw, "思考中") {
		t.Fatalf("转轮收口后不该留下残行: %q", raw)
	}
	order := []string{"stream body", "grep", "[task] working"}
	last := -1
	for _, want := range order {
		idx := strings.Index(raw, want)
		if idx < 0 {
			t.Fatalf("缺少 %q: %q", want, raw)
		}
		if idx < last {
			t.Fatalf("输出顺序不稳: %q", raw)
		}
		last = idx
	}

	// 预打字只写草稿区,不碰 transcript。
	bx := newInputBox(&draftBuf, func() int { return 80 })
	bx.alt = &altLayout{height: 30, width: 80}
	bx.th = theme.Spectrum()
	bx.Draft("pretyped", 8)
	if !strings.Contains(draftBuf.String(), "pretyped") {
		t.Fatalf("草稿应显示在输入框区: %q", draftBuf.String())
	}
	if strings.Contains(transBuf.String(), "pretyped") {
		t.Fatalf("预打字不得进 transcript: %q", transBuf.String())
	}
	bx.ClearDraft()
	if !strings.Contains(draftBuf.String(), clearRow(22)) {
		t.Fatalf("草稿收起应清掉底栏首行: %q", draftBuf.String())
	}
}

// 预打字缓冲在回合结束后仍可取回(草稿只是显示层,parser 缓冲不动)。
func TestPretypingDraftPreserved(t *testing.T) {
	src := &lineSource{} // 纯缓冲语义,不探测终端
	src.SetRunning(true)
	p := newInputParser()
	p.SetRich(true)
	evs := p.feed([]byte("draft text"))
	if len(evs) == 0 {
		t.Fatal("应有回显事件")
	}
	if got := p.Text(); got != "draft text" {
		t.Fatalf("预打字应留在编辑缓冲: %q", got)
	}
	src.SetRunning(false)
	if src.IsRunning() {
		t.Fatal("SetRunning(false) 后应回到非运行态")
	}
}
