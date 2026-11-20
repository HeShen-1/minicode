//go:build linux

package main

import "testing"

// #59 评审清账:OSC11 分量解析方向。取**前**两位(高端字节)——直接发
// 16-bit 原值的终端(50% 灰 = 8000)取末两位会误判全黑;按规范缩放的
// 终端(8080)前后两位等价,判定不回归。
func TestParseOSC11ComponentDirection(t *testing.T) {
	cases := []struct {
		name  string
		input string
		light bool
	}{
		{"4位原值 50% 灰(修过的 bug)", "rgb:8000/8000/8000", true},
		{"4位缩放 50% 灰(等价不回归)", "rgb:8080/8080/8080", true},
		{"4位纯白", "rgb:ffff/ffff/ffff", true},
		{"4位纯黑", "rgb:0000/0000/0000", false},
		{"4位暗色", "rgb:2e2e/3434/4040", false},
		{"2位亮", "rgb:fd/fd/fd", true},
		{"2位暗", "rgb:1e/1e/28", false},
		{"1位缩写", "rgb:f/f/f", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseOSC11("\x1b]11;" + tc.input + "\x1b\\")
			if !ok {
				t.Fatalf("%s 应解析成功", tc.input)
			}
			if got != tc.light {
				t.Fatalf("%s 亮度判定 = %v, want %v", tc.input, got, tc.light)
			}
		})
	}
}

// 帧边界:BEL 终止符与分块到达(查询响应可能拆两截)。
func TestParseOSC11Framing(t *testing.T) {
	if got, ok := parseOSC11("\x1b]11;rgb:ff/ff/ff\a"); !ok || !got {
		t.Fatalf("BEL 终止符应判亮: %v %v", got, ok)
	}
	if _, ok := parseOSC11("\x1b]10;rgb:"); ok {
		t.Fatal("非 11 查询不该命中")
	}
	half, ok := parseOSC11("\x1b]11;rgb:00")
	if ok || half {
		t.Fatal("不完整响应不该判定成功")
	}
}
