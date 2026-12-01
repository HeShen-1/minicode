package tui

import "github.com/rivo/uniseg"

// FitHints 键位提示条目的整条省略规则(#71 输入框底边框、#93 欢迎卡提示行
// 共用):从右往左整条丢,返回能放进 avail 格的最长前缀(条目间 2 空格);
// 一条都放不下返回 nil。绝不截半条、绝不折行——半条键位提示比没有更误导。
// 纯搬自 cmd/minicode/box_keyhints.go 的 fitBorderHints,行为逐字节不变。
func FitHints(hints []string, avail int) []string {
	for k := len(hints); k > 0; k-- {
		if HintsWidth(hints[:k]) <= avail {
			return hints[:k]
		}
	}
	return nil
}

// HintsWidth 若干条目以 2 空格相接时的显示宽度(条目本身按显示宽计,不数
// 转义序列)。
func HintsWidth(hints []string) int {
	if len(hints) == 0 {
		return 0
	}
	w := 0
	for _, h := range hints {
		w += uniseg.StringWidth(h) + 2
	}
	return w - 2
}
