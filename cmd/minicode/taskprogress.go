// taskprogress.go — #49 task 子代理嵌套进度块。
//
// 每个子代理一组块:标题块(轮次+工具摘要,原地更新)+ 明细子块(turn/工具/报告)。
// 块 ID 稳定,行号会随折行漂移(#34);所有方法经 toolView 的 tv.mu 串行,
// 与 Ctrl-O 读循环、agent goroutine 共用同一把锁,无需第二把锁。
package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

type taskProgressView struct {
	groups map[int]*taskGroup
	detail bool // [ui].task_progress:false → 不写实时明细,只留标题/收口
}

type taskGroup struct {
	title       blockID
	details     []blockID
	detailLines []string
	turn        int
	summary     string
}

func newTaskProgressView(detail bool) *taskProgressView {
	return &taskProgressView{groups: make(map[int]*taskGroup), detail: detail}
}

// startLocked 开一组块:标题行 + 任务说明明细。调用方持 tv.mu。
func (v *taskProgressView) startLocked(tv *toolView, id int, prompt string) {
	line := fmt.Sprintf("▸ task #%d · turn 0 · %s", id, clipText(firstTextLine(prompt), 40))
	title := tv.trans.addLine(line, tv.termWidth())
	g := &taskGroup{title: title}
	v.groups[id] = g
	if v.detail {
		v.addLocked(tv, g, "  └─ 任务: "+clipText(strings.ReplaceAll(prompt, "\n", " "), 100))
	}
}

func (v *taskProgressView) turnLocked(tv *toolView, id, turn int) {
	g := v.groups[id]
	if g == nil || g.turn == turn {
		return
	}
	g.turn = turn
	v.titleLocked(tv, g, id)
	if v.detail {
		v.addLocked(tv, g, fmt.Sprintf("  └─ turn %d", turn))
	}
}

func (v *taskProgressView) toolLocked(tv *toolView, id int, name string, input map[string]any) {
	g := v.groups[id]
	if g == nil {
		return
	}
	shown := name
	if c, ok := input["command"].(string); ok && c != "" {
		shown = name + " " + clipText(c, 40)
	}
	g.summary = shown
	v.titleLocked(tv, g, id)
	if v.detail {
		v.addLocked(tv, g, "  └─ "+shown)
	}
}

// doneLocked 收口:标题变「完成/失败」+报告字数;报告正文进明细(可折叠子块)。
func (v *taskProgressView) doneLocked(tv *toolView, id int, report string, isErr, truncated bool) {
	g := v.groups[id]
	if g == nil {
		return
	}
	mark := "▪"
	if isErr {
		mark = "✖"
	}
	text := fmt.Sprintf("%s task #%d 完成 · 报告 %d 字", mark, id, utf8.RuneCountInString(report))
	if isErr {
		text = fmt.Sprintf("%s task #%d 失败 · 报告 %d 字", mark, id, utf8.RuneCountInString(report))
	}
	if truncated {
		text += " (报告已截断)"
	}
	tv.trans.updateBlock(g.title, text, tv.termWidth())
	// 报告正文即使关了实时明细也要留(收口行的一部分,#49 验收)。
	for i, ln := range strings.Split(report, "\n") {
		if i >= 12 {
			v.addLocked(tv, g, "  └─ …(报告余下省略)")
			break
		}
		v.addLocked(tv, g, "  └─ "+clipText(ln, 120))
	}
}

func (v *taskProgressView) cancelLocked(tv *toolView, id int) {
	g := v.groups[id]
	if g == nil {
		return
	}
	tv.trans.updateBlock(g.title, fmt.Sprintf("▪ task #%d 已取消", id), tv.termWidth())
	v.addLocked(tv, g, "  └─ 主回合中断,子代理已一并取消")
}

func (v *taskProgressView) titleLocked(tv *toolView, g *taskGroup, id int) {
	summary := g.summary
	if summary == "" {
		summary = "运行中…"
	}
	tv.trans.updateBlock(g.title,
		fmt.Sprintf("▸ task #%d · turn %d · %s", id, g.turn, clipText(summary, 50)), tv.termWidth())
}

// addLocked 追加一条明细块,插在最后一条明细之后保持时序;超上限删最旧。
func (v *taskProgressView) addLocked(tv *toolView, g *taskGroup, line string) {
	anchor := g.title
	if len(g.details) > 0 {
		anchor = g.details[len(g.details)-1]
	}
	ids := tv.trans.insertBlocksAfter(anchor, []string{line})
	g.details = append(g.details, ids...)
	g.detailLines = append(g.detailLines, line)
	const capDetails = 30
	if len(g.details) > capDetails {
		n := len(g.details) - capDetails
		tv.trans.removeBlocks(g.details[:n])
		g.details = g.details[n:]
		g.detailLines = g.detailLines[n:]
	}
}

// blocksLocked 给 Ctrl+O 全场查看器用(#49:报告与过程明细可展开)。
func (v *taskProgressView) blocksLocked() []toolBlockInfo {
	var out []toolBlockInfo
	for _, g := range v.groups {
		out = append(out, toolBlockInfo{ID: g.title, Name: "task", Details: append([]string(nil), g.detailLines...)})
	}
	return out
}

func firstTextLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
