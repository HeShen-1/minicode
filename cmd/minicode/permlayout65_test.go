package main

// permlayout65_test.go — 授权期间布局消失 / 回来(#65 评审:锁序与空指针)。
// 等待中缩窗(transcript 被摘掉)再允许/拒绝,布局回来后状态属实;问询跨
// 布局切换不断线;权限状态切换与并发输出/重排同时进行(-race 下干净)。

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// ---- 授权期间布局消失 / 回来(评审:锁序与空指针)----

// 等授权时窗口缩到 line-mode(transcript 被摘掉):状态照常推进、不崩;
// 布局回来按最新状态补画——不留「等待确认」的残行,也不把已完成的工具
// 画回运行中。
func TestToolLineStatesSurviveLayoutLoss(t *testing.T) {
	withTheme(t, theme.Spectrum())
	oldTTY := statusTTY
	statusTTY = true // 真实流程是 TTY:布局不在时的历史行按 TTY 口径(未执行/扣等待)
	t.Cleanup(func() { statusTTY = oldTTY })
	in := map[string]any{"command": "echo hi"}
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"}

	// 模态开着 → 布局消失 → 批准 → 布局回来 → 完成
	f := newAltFixture(t)
	tv := newToolView(f.tr, func() int { return 80 }, t.TempDir())
	tv.Start("run_command", in)
	tv.PermissionAsked(req)
	tv.SetTranscript(nil)
	tv.PermissionAsked(req) // 重复通知:无画面可改,也不重复计时
	tv.PermissionResolved(true)
	tv.SetTranscript(f.tr)
	if line := lastLine(f.tr); !strings.Contains(line, "运行中…") {
		t.Fatalf("布局回来应显示运行中,而不是过期的等待确认, got %q", line)
	}
	if !tv.Finish("run_command", in, "[exit 0]", false, time.Millisecond) {
		t.Fatal("布局在场应命中原行")
	}
	if line := strings.TrimSpace(lastLine(f.tr)); !strings.HasPrefix(line, "✔") {
		t.Fatalf("完成行 %q", line)
	}

	// 模态开着 → 布局消失 → 拒绝 → 完成(经 replChrome 走历史行)→ 布局回来:
	// 屏上只有一行,是未执行行(不是历史行 + 原来的块两行)。
	f = newAltFixture(t)
	tv = newToolView(f.tr, func() int { return 80 }, t.TempDir())
	chrome := replChrome{w: f.tr.writer(), tool: tv, clock: &permClock{}}
	tv.Start("run_command", in)
	tv.PermissionAsked(req)
	tv.SetTranscript(nil) // 真实流程里 publish 同时把 transcript 改回沿光标写
	f.tr.setAnchored(false)
	chrome.PermissionAsked(req)
	chrome.PermissionResolved(false)
	chrome.ToolCalled("run_command", in, "用户拒绝执行该命令。", false, time.Second)
	tv.SetTranscript(f.tr)
	f.tr.setAnchored(true)
	f.tr.repaint(79)
	hits := []string{}
	for _, l := range f.screen() {
		if strings.Contains(l, "echo hi") {
			hits = append(hits, strings.TrimSpace(tui.Strip(l)))
		}
	}
	if len(hits) != 1 || !strings.HasPrefix(hits[0], "✖") || !strings.Contains(hits[0], "用户拒绝") {
		t.Fatalf("布局回来应只有一行未执行行, got %q", hits)
	}
	tv.Toggle() // 历史行不是可展开的块:Ctrl-O 是 no-op,不得把 expanded 置真
	if blocks := tv.ToolBlocks(); len(blocks) != 0 {
		t.Fatalf("被撤掉的块不该再报给查看器, got %d", len(blocks))
	}

	// 模态开着 → 布局消失 → 批准并在 line-mode 里跑完 → 布局回来:同样只有
	// 一行,是完成行。
	f = newAltFixture(t)
	tv = newToolView(f.tr, func() int { return 80 }, t.TempDir())
	chrome = replChrome{w: f.tr.writer(), tool: tv, clock: &permClock{}}
	tv.Start("run_command", in)
	tv.PermissionAsked(req)
	tv.SetTranscript(nil)
	f.tr.setAnchored(false)
	chrome.PermissionResolved(true)
	chrome.ToolCalled("run_command", in, "[exit 0]", false, time.Second)
	tv.SetTranscript(f.tr)
	f.tr.setAnchored(true)
	f.tr.repaint(79)
	hits = hits[:0]
	for _, l := range f.screen() {
		if strings.Contains(l, "echo hi") {
			hits = append(hits, strings.TrimSpace(tui.Strip(l)))
		}
	}
	if len(hits) != 1 || !strings.HasPrefix(hits[0], "✔") || !strings.Contains(hits[0], "exit 0") {
		t.Fatalf("布局不在期间跑完的工具,回来应只有一行完成行, got %q", hits)
	}
}

// 权限问询跨布局切换不断线:模态开着时布局消失 → 补出文本三段式(还能答),
// ⏎ 仍是一次允许,落槌后换行;布局在落槌前回来 → 重画模态。line-mode 里
// 挂着的文本问询遇到布局出现 → 也换成模态。
func TestPermissionAskFollowsLayoutChanges(t *testing.T) {
	withTheme(t, theme.Spectrum())
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"}
	alt := &altLayout{height: 24, width: 80}

	// 模态 →(缩到 line-mode)文本三段式 → 落槌
	f := newAltFixture(t)
	f.box.th = theme.Spectrum()
	f.box.active = true
	src := &lineSource{out: f.buf, box: f.box, parser: newInputParser()}
	if !f.box.OpenPermission(req, "命令默认逐条确认") {
		t.Fatal("固定布局应弹模态")
	}
	if rows := f.screen(); !strings.Contains(joinRows(rows[15:]), "需要确认") {
		t.Fatalf("模态应画在底部保留区, got %q", rows[15:])
	}
	// 窗口缩到 line-mode:真实流程先 ExitAlt(回到主屏、光标回到进 alt 前的位置),
	// 再 publish(setAnchored(false) + SetLayout)。这里用清屏归位模拟主屏。
	f.buf.WriteString("\x1b[2J\x1b[H")
	f.tr.setAnchored(false)
	f.box.SetLayout(nil, f.tr, 24)
	rows := f.screen()
	if row := f.vt.find("[确认] 要执行: echo hi"); row != 0 {
		t.Fatalf("模态随 alt-screen 消失后应补出文本三段式, got %q", rows[:3])
	}
	if f.box.PermissionActive() {
		t.Fatal("文本形态下不该报告模态在屏上")
	}
	src.perm = &permWait{ch: make(chan permDecision, 1)}
	src.finishPermission(true, false) // 文本形态:⏎ / y 的落槌路径
	fmt.Fprintln(f.tr.writer(), "after answer")
	rows = f.screen()
	// 文本三段式占三行(问句 / 原因 / 允许吗),落槌补的换行让后续输出从下一行
	// 行首开始;输入框不按固定布局的旧行数在这里重画(会把问句盖掉)。
	prompt, after := f.vt.find("[确认]"), f.vt.find("after answer")
	if prompt < 0 || after != prompt+3 || !strings.HasPrefix(rows[after], "after answer") {
		t.Fatalf("落槌后应补换行,后续输出另起一行(prompt=%d after=%d), got %q", prompt, after, rows[:6])
	}
	if strings.Contains(joinRows(rows[:after]), "╭") || f.box.IsActive() {
		t.Fatalf("文本形态收尾不该在问句附近重画输入框, got %q", rows[:after])
	}
	if f.box.PermissionActive() || src.permissionPending() {
		t.Fatal("落槌后问询应结束")
	}

	// 模态 → 文本三段式 →(落槌前布局回来)重画模态
	f = newAltFixture(t)
	f.box.th = theme.Spectrum()
	f.box.active = true
	f.box.OpenPermission(req, "原因甲")
	f.screen()
	f.buf.WriteString("\x1b[2J\x1b[H")
	f.tr.setAnchored(false)
	f.box.SetLayout(nil, f.tr, 24)
	if tui.Strip(f.buf.String()) == "" || !strings.Contains(tui.Strip(f.buf.String()), "[确认]") {
		t.Fatalf("布局消失时应补出文本三段式, got %q", f.buf.String())
	}
	f.screen()
	f.buf.Reset()
	f.tr.setAnchored(true)
	f.box.SetLayout(alt, f.tr, 7)
	rows = f.screen()
	if !f.box.PermissionActive() || !strings.Contains(joinRows(rows[15:]), "需要确认") {
		t.Fatalf("布局回来应重画模态, got %q", rows[15:])
	}
	if tui.Strip(f.buf.String()) != "" && strings.Contains(tui.Strip(f.buf.String()), "[确认]") {
		t.Fatalf("文本三段式只补一次, got %q", tui.Strip(f.buf.String()))
	}

	// line-mode 里挂着的文本问询 → 布局出现 → 换成模态
	f = newAltFixture(t)
	f.box.th = theme.Spectrum()
	altLess := newInputBox(f.buf, func() int { return 80 })
	altLess.th = theme.Spectrum()
	if altLess.OpenPermission(req, "原因乙") {
		t.Fatal("line-mode 不该弹模态")
	}
	if altLess.PermissionActive() {
		t.Fatal("line-mode 的问询不在屏上以模态示人")
	}
	altLess.SetLayout(alt, f.tr, 7)
	rows = f.screen()
	if !altLess.PermissionActive() || !strings.Contains(joinRows(rows[15:]), "需要确认") {
		t.Fatalf("布局出现后文本问询应换成模态, got %q", rows[15:])
	}
}

// 锁序与并发:权限状态切换(问询挂起/落槌、布局摘掉/接回)与 transcript 的
// 别的写者(正文、工具行、改窗重排、回看)同时进行。go test -race 下干净。
func TestToolLineStatesRaceWithTranscriptWriters(t *testing.T) {
	withTheme(t, theme.Spectrum())
	var buf syncBuf
	tr := newTranscript(&buf, 2, 15)
	tr.setAnchored(true)
	tv := newToolView(tr, func() int { return 80 }, t.TempDir())
	in := map[string]any{"command": "echo hi"}
	req := permission.Request{Tool: "run_command", Action: permission.ActionExecute, Command: "echo hi"}

	const rounds = 300
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // 模拟 agent goroutine:工具开始 → 等授权 → 落槌 → 完成
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			tv.Start("run_command", in)
			tv.PermissionAsked(req)
			tv.PermissionResolved(i%2 == 0)
			tv.Finish("run_command", in, "用户拒绝执行该命令。", false, time.Millisecond)
		}
	}()
	go func() { // 模拟主 goroutine / 流式正文 / 读循环:摘挂布局、写行、重排、回看
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			tv.SetTranscript(nil)
			tv.PermissionAsked(req)
			tv.PermissionResolved(true)
			tv.SetTranscript(tr)
			fmt.Fprintf(tr.writer(), "streamed line %d\n", i)
			tr.addLine("  ✔ other(glob) → hit", 79)
			tr.reflow(60, 2, 15)
			tr.repaint(60)
			tr.scrollBy(-1)
			tr.live()
			tr.repaint(79)
		}
	}()
	wg.Wait()
	tv.mu.Lock()
	cur := tv.cur
	stale := cur != nil && (cur.Awaiting || (cur.Denied && cur.Duration == 0))
	tv.mu.Unlock()
	if stale {
		t.Fatal("并发之后工具不应停在等待确认 / 未收口的状态")
	}
}
