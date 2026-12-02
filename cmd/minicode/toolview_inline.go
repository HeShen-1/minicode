package main

import (
	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/tui/diffrender"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

// inlineDiffPreview 的最近一份排版由 transcript 在锁内共享(#98)。
type inlineDiffPreview struct {
	cfg       toolcard.Config
	lines     []diff.Line
	lang      string
	maxLines  int
	width     int
	formatted []string
}

func newInlineDiffPreview(cfg toolcard.Config, lines []diff.Line, lang string, maxLines int) *inlineDiffPreview {
	return &inlineDiffPreview{cfg: cfg, lines: lines, lang: lang, maxLines: maxLines}
}

func (p *inlineDiffPreview) rows(width int) []string {
	if p.formatted == nil || p.width != width {
		// #98:reflow 也可能传入完整屏宽,始终为终端 pending-wrap 留一列。
		columnLimit := max(1, width-1)
		opts := diffrender.Options{Theme: p.cfg.Theme, Lang: p.lang, Width: max(1, toolcard.CompactBodyWidth(columnLimit))}
		diffRows := diffrender.Compact(p.lines, opts, p.maxLines)
		p.formatted = toolcard.CompactPreview(p.cfg, toolcard.State{CompactDiff: diffRows}, columnLimit)
		p.width = width
	}
	return p.formatted
}

func (tv *toolView) toggleDiffDetailsLocked(cur *liveTool, cfg toolcard.Config, width int) {
	details := toolcard.Details(cfg, cur.State)
	if !cur.Expanded && len(details) == 0 {
		return
	}
	cur.Expanded = !cur.Expanded
	title := toolcard.Title(cfg, cur.State)
	if cur.Expanded {
		tv.trans.replaceToolBody(cur.id, title, details, nil, width, true)
		return
	}
	var body widthToolBody
	if cur.inline != nil {
		body = cur.inline
	}
	tv.trans.replaceToolBody(cur.id, title, nil, body, width, true)
}
