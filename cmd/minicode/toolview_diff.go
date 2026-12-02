package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/syntax"
	"github.com/HeShen-1/minicode/internal/tui/diffrender"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
)

const toolSnapshotMax = 2 << 20

// finishDiffLocked 用一次比较定稿明细、标题统计和紧凑预览(#97/#98)。
func (tv *toolView) finishDiffLocked(cur *liveTool, cfg toolcard.Config) {
	if cur.IsErr {
		cur.Diff.New = cur.Diff.Old // 失败/拒绝:文件没变,别给出会误导的 diff
		return
	}
	tv.captureNewLocked(cur)
	if !cur.diffReady() {
		return
	}
	lines, stats := diff.ParseWithStats(cur.Diff.Old, cur.Diff.New)
	opts := diffrender.Options{Theme: cfg.Theme, Lang: syntax.Lang(cur.Diff.Path), LegacyToolDetail: true}
	cur.Diff.Lines = diffrender.Render(lines, opts)
	cur.DiffStats = toolcard.DiffStats(stats)
	if stats.CountsKnown && stats.Added+stats.Removed > 0 {
		if cur.Duration == 0 {
			cur.Duration = time.Nanosecond // #98:成功变更即使扣完问询耗时,标题也要收口。
		}
		if tv.enabledLocked() && tv.inlineDiffLines > 0 {
			cur.inline = newInlineDiffPreview(cfg, lines, opts.Lang, tv.inlineDiffLines)
		}
	}
}

// snapshot 执行前读旧文件(write/edit)。ok 表示内容可信:
// 文件不存在按空文件处理(新建),空文件读回 "" 也可信;超过上限或
// 读失败则 ok=false——调用方不得把 "" 当成空文件做 diff。
func (tv *toolView) snapshot(input map[string]any) (string, bool) {
	path := inputPath(input)
	if path == "" {
		return "", false
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(tv.base, path)
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", true // 新建文件:旧内容确为空
		}
		return "", false
	}
	if info.Size() > toolSnapshotMax {
		return "", false // 大文件不采样:没有可信旧内容,也就没有 diff
	}
	data, err := os.ReadFile(abs)
	if err != nil || len(data) > toolSnapshotMax {
		return "", false
	}
	return string(data), true
}

// captureNewLocked 取执行后的内容:write 用入参,edit 读回文件(读不到
// 就在旧内容上按 old/new 推演,保证模态/展开仍有预览)。
// 旧快照不可信时直接放弃:不读回可能很大的整文件,也不伪造 diff。
func (tv *toolView) captureNewLocked(cur *liveTool) {
	if !cur.Diff.OldKnown {
		cur.Diff.New, cur.Diff.NewKnown = "", false
		return
	}
	switch cur.Name {
	case "write_file":
		cur.setNewSnapshot(cur.Input["content"])
	case "edit_file":
		path := inputPath(cur.Input)
		if path != "" {
			abs := path
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(tv.base, path)
			}
			if info, err := os.Stat(abs); err == nil {
				if info.Size() > toolSnapshotMax {
					return
				}
				if data, err := os.ReadFile(abs); err == nil {
					cur.setNewSnapshot(string(data))
					return
				}
			}
		}
		old, _ := cur.Input["old_string"].(string)
		newText, _ := cur.Input["new_string"].(string)
		replaceAll, _ := cur.Input["replace_all"].(bool)
		count := 1
		if replaceAll {
			count = -1
		}
		if old != "" {
			cur.setNewSnapshot(strings.Replace(cur.Diff.Old, old, newText, count))
		}
	}
}

// #98:回看可信需要两侧都在快照预算内,写入也可能把小文件扩成大文件。
func (cur *liveTool) setNewSnapshot(value any) {
	if s, ok := value.(string); ok && len(s) <= toolSnapshotMax {
		cur.Diff.New, cur.Diff.NewKnown = s, true
	}
}

// inputPath 取 write/edit 入参里的文件路径:宿主的文件快照(snapshot /
// captureNewLocked)与历史记录按它读盘,组件不碰。
func inputPath(input map[string]any) string {
	p, _ := input["path"].(string)
	return p
}
