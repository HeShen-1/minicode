package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/HeShen-1/minicode/internal/diff"
	"github.com/HeShen-1/minicode/internal/syntax"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui/diffrender"
)

const toolSnapshotMax = 2 << 20

// finishDiffLocked 在工具完成时定稿 diff 明细。历史与 Ctrl-O 共用这份结果(#97)。
func (tv *toolView) finishDiffLocked(cur *liveTool, th theme.Theme) {
	if cur.IsErr {
		cur.Diff.New = cur.Diff.Old // 失败/拒绝:文件没变,别给出会误导的 diff
		return
	}
	tv.captureNewLocked(cur)
	if cur.diffReady() {
		// #97:保留工具卡明细的旧字节;#98 的新预览按需使用默认着色。
		opts := diffrender.Options{Theme: th, Lang: syntax.Lang(cur.Diff.Path), LegacyToolDetail: true}
		cur.Diff.Lines = diffrender.Render(diff.Parse(cur.Diff.Old, cur.Diff.New), opts)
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
	if err != nil {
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
		cur.Diff.New, _ = cur.Input["content"].(string)
		cur.Diff.NewKnown = true
	case "edit_file":
		path := inputPath(cur.Input)
		if path != "" {
			abs := path
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(tv.base, path)
			}
			if data, err := os.ReadFile(abs); err == nil {
				cur.Diff.New = string(data)
				cur.Diff.NewKnown = true
				return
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
			cur.Diff.New = strings.Replace(cur.Diff.Old, old, newText, count)
			cur.Diff.NewKnown = true
		}
	}
}

// inputPath 取 write/edit 入参里的文件路径:宿主的文件快照(snapshot /
// captureNewLocked)与历史记录按它读盘,组件不碰。
func inputPath(input map[string]any) string {
	p, _ := input["path"].(string)
	return p
}
