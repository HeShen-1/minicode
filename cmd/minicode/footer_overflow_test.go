package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/theme"
)

// 屏上用到的最大绝对行号(CUP);footer 溢出 = 写到了 height 之后。
var cupRow = regexp.MustCompile(`\x1b\[(\d+);1H`)

func maxCupRow(out string) int {
	max := 0
	for _, m := range cupRow.FindAllStringSubmatch(out, -1) {
		var n int
		for _, c := range m[1] {
			n = n*10 + int(c-'0')
		}
		if n > max {
			max = n
		}
	}
	return max
}

// 框 + 状态行 + 提示行 + 菜单 5 行必须整体落在底部保留区(altFooterRows=9)
// 之内;此前 menuVis 下限 5 不计入预算,开菜单就写穿屏底,终端滚动卷走
// footer——Ghostty 多轮思考中侵入 footer 的根因。
func TestAltFooterNeverOverflowsScreen(t *testing.T) {
	for _, tc := range []struct {
		name   string
		h      int
		buffer string
		status string
		hint   string
	}{
		{"菜单+状态行", 24, "/", "status", ""},
		{"菜单+状态行+提示", 24, "/", "status", "再按一次退出"},
		{"多行内容+状态行", 24, "l1\nl2\nl3\nl4\nl5\nl6\nl7\nl8", "status", ""},
		{"长行软换行+菜单", 12, "/" + string(bytes.Repeat([]byte("x"), 200)), "status", "hint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			b := newInputBox(&out, func() int { return 80 })
			b.alt = &altLayout{height: tc.h, width: 80}
			b.trans = newTranscript(&out, b.alt.regionTop(), b.alt.regionBottom())
			b.vis = 7
			b.statusText = tc.status
			b.hint = tc.hint
			b.DrawPrompt(theme.Plain(), tc.buffer)
			if got := maxCupRow(out.String()); got > tc.h {
				t.Fatalf("footer 写到了第 %d 行(屏高 %d):溢出屏底\n%q", got, tc.h, out.String())
			}
		})
	}
}

// 回归:menuVis 被压到 0 时菜单必须真的不渲染(以前 menuWindow 兜底 3 行,
// 挤爆预算 → drawAlt 截尾砍掉状态行/提示行)。
func TestAltFooterKeepsStatusAndHint(t *testing.T) {
	for _, tc := range []struct {
		name   string
		h      int
		buffer string
	}{{"12 行屏", 12, "/"}, {"10 行屏", 10, "/"}} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			b := newInputBox(&out, func() int { return 80 })
			b.alt = &altLayout{height: tc.h, width: 80}
			b.trans = newTranscript(&out, b.alt.regionTop(), b.alt.regionBottom())
			b.vis = 7
			b.statusText = "status-mark"
			b.hint = "hint-mark"
			b.DrawPrompt(theme.Plain(), tc.buffer)
			got := out.String()
			if !strings.Contains(got, "status-mark") || !strings.Contains(got, "hint-mark") {
				t.Fatalf("footer 丢了状态行/提示行:\n%q", got)
			}
			if n := maxCupRow(got); n > tc.h {
				t.Fatalf("写到第 %d 行(屏高 %d)", n, tc.h)
			}
		})
	}
}
