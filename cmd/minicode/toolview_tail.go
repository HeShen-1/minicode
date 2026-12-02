package main

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/tui/tailbox"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

// 采集锁只保护运行环。其余状态由 tv.mu 串行化;定时器锁序 h.mu → tv.mu。
type commandTail struct {
	mu          sync.Mutex
	buffer      *tailbox.Buffer
	final       []tailbox.Line
	viewerTitle string
	generation  uint64
	background  int
	settled     bool
	exitCode    int
	elapsed     time.Duration
}

func newCommandTail() *commandTail { return &commandTail{buffer: tailbox.NewDetailBuffer()} }

func (tail *commandTail) discardBuffer() {
	if tail != nil {
		tail.mu.Lock()
		tail.buffer = nil
		tail.mu.Unlock()
	}
}

type tailBody struct {
	lines     []tailbox.Line
	opts      tailbox.Options
	formatted []string
}

func (b *tailBody) rows(width int) []string {
	if b.opts.Width != width || b.formatted == nil {
		b.opts.Width = width
		b.formatted = tailbox.Render(b.lines, b.opts)
	}
	return b.formatted
}

func (tv *toolView) paintTailLocked(cur *liveTool) {
	tail := cur.tail
	var body widthToolBody
	var details []string
	cfg := cardConfig()
	lines := tail.final
	if cur.Duration == 0 && !cur.TailCollapsed && tail.background == 0 {
		tail.mu.Lock()
		lines = tail.buffer.Snapshot(tv.commandTailLines)
		tail.mu.Unlock()
	}
	if len(lines) > 0 {
		body = &tailBody{lines: lines, opts: tailbox.Options{Theme: cfg.Theme, MaxLines: len(lines), IsError: cur.IsErr}}
	}
	if cur.Expanded {
		details = toolcard.Details(cfg, cur.State)
		body = nil
	}
	cur.trans.replaceBody(cur.id, toolcard.Title(cfg, cur.State), details, body, tv.termWidth(), tv.trans == cur.trans, true)
}

func (tv *toolView) toggleTailLocked(cur *liveTool) {
	if cur.Duration == 0 {
		if cur.tail.background != 0 {
			return
		}
		cur.TailCollapsed = !cur.TailCollapsed
	} else {
		if !toolcard.HasDetails(cur.State) {
			return
		}
		cur.Expanded = !cur.Expanded
	}
	tv.paintTailLocked(cur)
}

// 只有进程已退出时才封口,超时返回之后的字节仍属于原卡(#86 / #103)。
func (tail *commandTail) freeze(cur *liveTool) {
	tail.mu.Lock()
	defer tail.mu.Unlock()
	tail.buffer.End(tailbox.Stdout)
	tail.buffer.End(tailbox.Stderr)
	snapshot := tail.buffer.Snapshot
	if commandFailed(cur.Name, cur.Preview) || (tail.settled && tail.exitCode != 0) {
		snapshot = tail.buffer.FailureSnapshot
	}
	if cur.IsErr {
		tail.final = snapshot(6)
	}
	rows := snapshot(toolDetailMaxLines)
	tail.buffer = nil
	var output []string
	for _, row := range rows {
		text := row.Text
		if row.Truncated {
			text += "…"
		}
		output = append(output, text)
	}
	cur.Output = strings.Join(output, "\n")
	if strings.TrimSpace(cur.Output) == "" {
		tail.final = nil
		cur.Output = ""
		if !cur.IsErr {
			cur.Output = "命令未产生输出"
		}
	}
}

func (tv *toolView) finishTailLocked(cur *liveTool) {
	tail := cur.tail
	cur.Duration = max(time.Nanosecond, cur.Duration)
	cur.Expanded = false
	if tail.settled {
		tail.setBackgroundStatus(cur)
	}
	cfg := cardConfig()
	if tail.background == 0 || tail.settled {
		tail.freeze(cur)
		if !cur.IsErr && tail.background == 0 {
			tail.viewerTitle = successViewerTitle(cfg, cur.State)
		}
	}
	tv.paintTailLocked(cur)
	tv.rememberLocked(cur, toolcard.DoneLine(cfg, cur.State), toolcard.Details(cfg, cur.State))
}

func (tv *toolView) transferTail(b *commandBind, bgID int) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	b.tail.background = bgID
	if cur := tv.cur; cur != nil && cur.tail == b.tail {
		b.card = cur
		tv.backgroundBinds[b] = struct{}{}
		cur.TailCollapsed, cur.Expanded = true, false
		cur.Preview = fmt.Sprintf("已转后台任务 #%d", bgID)
		tv.paintTailLocked(cur)
	}
}

func (tv *toolView) completeBackgroundTail(b *commandBind, bgID, exitCode int) {
	tv.mu.Lock()
	defer tv.mu.Unlock()
	tail, cur := b.tail, b.card
	delete(tv.backgroundBinds, b)
	b.card = nil
	if cur == nil || cur.tail != tail || tail.generation != tv.generation || (tv.trans != nil && tv.trans != cur.trans) || tail.background != bgID || (!cur.trans.has(cur.id) && !cur.lineModeCompletion) {
		return
	}
	tail.settled, tail.exitCode, tail.elapsed = true, exitCode, time.Since(b.started)
	if cur.Duration == 0 {
		return
	} // ToolCalled 随后收到前台移交回执,在那里统一定稿。
	for _, h := range tv.history {
		if h.ID == cur.id && h.inlineTranscript == cur.trans {
			tv.finishTailLocked(cur)
			return
		}
	}
	// 历史已淘汰,只更新仍属于该代记录本的标题。
	tail.setBackgroundStatus(cur)
	cur.Output = ""
	tail.discardBuffer()
	cur.trans.replaceBody(cur.id, toolcard.DoneLine(cardConfig(), cur.State), nil, nil, tv.termWidth(), cur.trans == tv.trans, true)
}

func (tail *commandTail) setBackgroundStatus(cur *liveTool) {
	cur.Duration, cur.IsErr = tail.elapsed, tail.exitCode != 0
	cur.Preview = fmt.Sprintf("后台 #%d 完成 → exit %d", tail.background, tail.exitCode)
}

// #103:成功卡在全场查看器沿用首输出摘要;只渲染净化后的第一条非空输出。
func successViewerTitle(cfg toolcard.Config, state toolcard.State) string {
	state.CommandTail = false
	head, raw, _ := strings.Cut(state.Preview, "\n")
	state.Preview = head
	var cleaner tailbox.Buffer
	for part := range strings.SplitAfterSeq(raw, "\n") {
		cleaner.Write(tailbox.Stdout, []byte(part))
		rows := cleaner.Snapshot(1)
		if len(rows) != 0 && strings.TrimSpace(rows[0].Text) != "" {
			state.Preview += "\n" + rows[0].Text
			break
		}
	}
	return toolcard.Title(cfg, state)
}
