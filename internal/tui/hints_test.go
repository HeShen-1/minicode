package tui

import "testing"

// FitHints 的整条省略规则(#71 / #93):条目间 2 空格,放得下全给,放不下
// 从右丢整条,绝不截半条;一条都放不下 → nil。
func TestFitHintsDropsWholeItemsFromTheRight(t *testing.T) {
	hints := []string{"? 键位面板", "/resume 续上次", "/init 生成指令文件"}
	cases := []struct {
		avail int
		want  []string
	}{
		{100, hints},
		{HintsWidth(hints), hints}, // 恰好放得下:阈值上不丢
		{HintsWidth(hints) - 1, hints[:2]},
		{HintsWidth(hints[:2]), hints[:2]},
		{HintsWidth(hints[:2]) - 1, hints[:1]},
		{HintsWidth(hints[:1]), hints[:1]},
		{HintsWidth(hints[:1]) - 1, nil}, // 一条都放不下 → nil,不截半条
		{0, nil},
		{-1, nil},
	}
	for _, c := range cases {
		got := FitHints(hints, c.avail)
		if len(got) != len(c.want) {
			t.Fatalf("FitHints(avail=%d) = %q, want %q", c.avail, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("FitHints(avail=%d) = %q, want %q", c.avail, got, c.want)
			}
		}
	}
	if FitHints(nil, 10) != nil {
		t.Fatal("空输入 = nil")
	}
	// 宽度按显示宽计:CJK 条目 2 格/字。
	if w := HintsWidth([]string{"ab"}); w != 2 {
		t.Fatalf("单条目宽度 = %d, want 2", w)
	}
	if w := HintsWidth([]string{"ab", "cd"}); w != 6 {
		t.Fatalf("两条目宽度 = %d, want 6", w)
	}
	if HintsWidth(nil) != 0 {
		t.Fatalf("空条目宽度 = %d, want 0", HintsWidth(nil))
	}
}
