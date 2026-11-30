package main

import (
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
)

// #80:预览只属于 "/resume " 候选框,/model、/theme 不得串显示会话摘要。
func TestPickerPreviewBoundToPrefix(t *testing.T) {
	preview := []string{"p1", "p2", "p3"}
	for prefix, want := range map[string]int{"/resume ": 3, "/model ": 0, "/theme ": 0} {
		b := newInputBox(nil, func() int { return 60 })
		b.SetPickerPreview("/resume ", func(int) []string { return preview })
		b.OpenPicker([]string{"a", "b"}, []string{"a", "b"}, prefix)
		if got := b.pickerStateOf().preview; len(got) != want {
			t.Errorf("prefix %q: preview = %q, want %d 行", prefix, got, want)
		}
	}
}

// #80:预览行只在有预览时占行;无预览的候选框行数与未设回调时一致。
func TestRenderBoxRowsPreviewRows(t *testing.T) {
	th := theme.Spectrum()
	open := pickerState{open: true, sel: 0, items: []string{"a", "b"}}
	preview := []string{"p1", "p2", "p3"}
	n := func(p pickerState) int {
		return len(renderBoxRows(th, 60, "/model a", menuState{}, 0, p, gaugeState{}))
	}
	plain := n(open)
	if withP := n(pickerState{open: true, sel: 0, items: open.items, preview: preview}); withP != plain+len(preview) {
		t.Errorf("有预览 %d 行,无预览 %d 行,应相差 %d", withP, plain, len(preview))
	}

	b := newInputBox(nil, func() int { return 60 })
	b.SetPickerPreview("/resume ", func(int) []string { return preview })
	b.OpenPicker(open.items, open.items, "/model ")
	if n(b.pickerStateOf()) != plain {
		t.Errorf("/model 候选框不应多占行")
	}
}
