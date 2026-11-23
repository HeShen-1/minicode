package main

import (
	"reflect"
	"testing"
)

// feedAll 把若干字节块依次喂进解析器,汇总全部事件——顺带覆盖"转义序列/多字节
// rune 跨块到达"的真实分块场景。
func feedAll(t *testing.T, p *inputParser, chunks ...string) []inputEvent {
	t.Helper()
	var evs []inputEvent
	for _, c := range chunks {
		evs = append(evs, p.feed([]byte(c))...)
	}
	return evs
}

// 只留 Line 事件,断言提交序列。
func lines(evs []inputEvent) []string {
	var out []string
	for _, e := range evs {
		if e.Kind == evLine {
			out = append(out, e.Text)
		}
	}
	return out
}

// 普通打字:可见字符逐个回显;\r 提交一行;\n 是 Ctrl-J(换行,#40),行模式
// 吞掉不提交;\r\n 只提交一次不双发。
func TestParserTypesAndSubmits(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "hi\r", "yo\n", "ok\r\n")

	var echoed string
	for _, e := range evs {
		if e.Kind == evEcho {
			echoed += e.Text
		}
	}
	if echoed != "hiyook" {
		t.Fatalf("可见字符应逐个回显, got %q", echoed)
	}
	if got := lines(evs); !reflect.DeepEqual(got, []string{"hi", "yook"}) {
		t.Fatalf("\\r 提交、\\n 不提交、\\r\\n 不双发, got %v", got)
	}
}

// Ctrl-J(0x0a)与 Shift/Alt+Enter 走同一换行路径(#40):富编辑插 \n,行模式吞掉。
func TestParserCtrlJNewline(t *testing.T) {
	p := newInputParser()
	p.SetRich(true)
	feedAll(t, p, "a\nb")
	if p.Text() != "a\nb" {
		t.Fatalf("Ctrl-J 应插入换行, got %q", p.Text())
	}
	if got := lines(feedAll(t, newInputParser(), "a\nb\r")); !reflect.DeepEqual(got, []string{"ab"}) {
		t.Fatalf("行模式 Ctrl-J 应吞掉不提交, got %v", got)
	}
}

// Shift+Tab(\x1b[Z):出事件、不进缓冲、不回显,之后打字不受影响。
func TestParserShiftTab(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "\x1b[Z", "a\r")

	if got := lines(evs); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("Shift+Tab 后正常提交, got %v", got)
	}
	kinds := []evKind{}
	for _, e := range evs {
		kinds = append(kinds, e.Kind)
	}
	if !reflect.DeepEqual(kinds, []evKind{evShiftTab, evEcho, evLine}) {
		t.Fatalf("事件序列应为 ShiftTab,Echo,Line, got %v", kinds)
	}
}

// bracketed paste:包裹内容整块进缓冲,内部换行不是 Enter;终止后才提交;
// 粘贴内容里的 \r\n 归一成 \n。
func TestParserBracketedPaste(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "\x1b[200~a=1\nb=2\r\n c=3\x1b[201~", "\r")

	if got := lines(evs); len(got) != 1 || got[0] != "a=1\nb=2\n c=3" {
		t.Fatalf("粘贴内容应作为一次多行输入提交(内部换行不执行), got %q", got)
	}
	var echoed string
	for _, e := range evs {
		if e.Kind == evEcho {
			echoed += e.Text
		}
	}
	if echoed != "a=1\nb=2\n c=3" {
		t.Fatalf("粘贴内容应回显且 \\r\\n 归一为 \\n, got %q", echoed)
	}
}

// 粘贴内容跨多块到达(真实终端按块送字节),终止标记也可能劈开。
func TestParserPasteAcrossChunks(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "\x1b[200~li", "ne1\nline2\x1b[", "201~", "\r")
	if got := lines(evs); len(got) != 1 || got[0] != "line1\nline2" {
		t.Fatalf("跨块粘贴应完整拼装后一次提交, got %q", got)
	}
}

// 字节逐个喂(最坏分块):粘贴起止标记劈到单字节粒度仍正确。
func TestParserPasteByteAtATime(t *testing.T) {
	p := newInputParser()
	var evs []inputEvent
	for _, c := range []string{"\x1b", "[", "2", "0", "0", "~", "x", "\x1b", "[", "2", "0", "1", "~", "\r"} {
		evs = append(evs, p.feed([]byte(c))...)
	}
	if got := lines(evs); !reflect.DeepEqual(got, []string{"x"}) {
		t.Fatalf("单字节分块粘贴, got %v", got)
	}
}

// 未知转义序列(方向键 \x1b[A、SS3 \x1bOB)整段吞掉:不进缓冲、不出事件。
func TestParserIgnoresUnknownEscape(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "\x1b[1;5A\x1bOP", "go\r") // 修饰方向键/其他 SS3 仍整段吞
	if got := lines(evs); !reflect.DeepEqual(got, []string{"go"}) {
		t.Fatalf("未知序列吞掉后正常提交, got %v", got)
	}
	for _, e := range evs {
		if e.Kind != evEcho && e.Kind != evLine {
			t.Fatalf("未知序列不得产生 ShiftTab/EOF 事件, got %+v", e)
		}
	}
}

// 退格(\x7f):按显示宽度抹除,中文双宽也要抹干净;空缓冲退格是 no-op。
func TestParserBackspaceCJK(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "你\x7f好\r")
	if got := lines(evs); !reflect.DeepEqual(got, []string{"好"}) {
		t.Fatalf("退格应删掉最后一个字, got %v", got)
	}
	var erased bool
	for _, e := range evs {
		if e.Kind == evErase {
			erased = true
			if e.Text == "" {
				t.Fatal("erase 事件必须携带回显抹除序列")
			}
		}
	}
	if !erased {
		t.Fatal("退格必须产生 erase 事件")
	}

	p2 := newInputParser()
	if evs := feedAll(t, p2, "\x7f"); len(evs) != 0 {
		t.Fatalf("空缓冲退格应为 no-op, got %+v", evs)
	}
}

// Ctrl-D:空行 = EOF(非 TTY 场景外的退出通道);非空行 = 删一个字。
func TestParserCtrlD(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "\x04")
	if len(evs) != 1 || evs[0].Kind != evEOF {
		t.Fatalf("空缓冲 Ctrl-D 应为 EOF, got %+v", evs)
	}

	p = newInputParser()
	evs = feedAll(t, p, "ab\x04\r")
	if got := lines(evs); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("非空 Ctrl-D 应删一个字, got %v", got)
	}
	hasEOF := false
	for _, e := range evs {
		if e.Kind == evEOF {
			hasEOF = true
		}
	}
	if hasEOF {
		t.Fatal("非空缓冲 Ctrl-D 不应是 EOF")
	}
}

// 坏字节不得永久挂起解析器(Review #4):0xC0/0xC1/0xF5-0xFF 根本开不出合法
// UTF-8 序列,老逻辑把它们当「半截 rune 等下一块」,一个坏字节永久卡死输入;
// 修后必须丢弃重同步,后续输入照常提交。
func TestParserBadLeadByteRecovers(t *testing.T) {
	for _, bad := range []byte{0xF5, 0xC0, 0xC1, 0xFF, 0xFE} {
		p := newInputParser()
		var line string
		for _, chunk := range [][]byte{{bad}, {'a'}, {'\r'}} {
			for _, ev := range p.feed(chunk) {
				if ev.Kind == evLine {
					line = ev.Text
				}
			}
		}
		if line != "a" {
			t.Fatalf("坏首字节 %#x 后喂 a/Enter 必须提交整行 %q(不得永久挂起), got %q", bad, "a", line)
		}
	}
}

// 合法首字节 + 坏续字节:整段按坏字节重同步,不吞掉后续正常输入。
func TestParserBadContinuationResyncs(t *testing.T) {
	p := newInputParser()
	if got := lines(feedAll(t, p, "\xe0\x80ok\r")); !reflect.DeepEqual(got, []string{"ok"}) {
		t.Fatalf("坏续字节应重同步并提交 ok, got %v", got)
	}
	// 合法两字节 rune 拆块到达:仍要等齐,不误丢
	p2 := newInputParser()
	evs := feedAll(t, p2, "\xc3", "\xa9\r") // é 拆两块
	if got := lines(evs); !reflect.DeepEqual(got, []string{"é"}) {
		t.Fatalf("跨块合法 rune 不得被重同步误删, got %v", got)
	}
}

// 半个多字节 rune 跨块:等下一块拼完整,不产生乱码。
func TestParserSplitRune(t *testing.T) {
	p := newInputParser()
	var evs []inputEvent
	b := []byte("你")
	for _, c := range b {
		evs = append(evs, p.feed([]byte{c})...)
	}
	evs = append(evs, p.feed([]byte("\r"))...)
	var echoed string
	for _, e := range evs {
		if e.Kind == evEcho {
			echoed += e.Text
		}
	}
	if echoed != "你" {
		t.Fatalf("跨块中文应完整回显, got %q", echoed)
	}
	if got := lines(evs); !reflect.DeepEqual(got, []string{"你"}) {
		t.Fatalf("跨块中文应完整提交, got %v", got)
	}
}

// ↑↓ 方向键(#33):出 evUp/evDown,不进缓冲;SS3 同。
func TestParserArrowKeys(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "\x1b[A\x1b[B\x1bOA", "go\r")
	var kinds []evKind
	for _, e := range evs {
		if e.Kind == evUp || e.Kind == evDown {
			kinds = append(kinds, e.Kind)
		}
	}
	if len(kinds) != 3 || kinds[0] != evUp || kinds[1] != evDown || kinds[2] != evUp {
		t.Fatalf("want up,down,up(SS3), got %v", kinds)
	}
}

// PageUp/PageDown(对话回看):出 evPageUp/evPageDown,不进缓冲。
func TestParserPageKeys(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "\x1b[5~\x1b[6~", "x\r")
	var kinds []evKind
	for _, e := range evs {
		if e.Kind == evPageUp || e.Kind == evPageDown {
			kinds = append(kinds, e.Kind)
		}
	}
	if len(kinds) != 2 || kinds[0] != evPageUp || kinds[1] != evPageDown {
		t.Fatalf("want pageup,pagedown, got %v", kinds)
	}
	if got := lines(evs); len(got) != 1 || got[0] != "x" {
		t.Fatalf("Page 键不得进缓冲, got %v", got)
	}
}

// SGR 鼠标滚轮:ESC[<64;x;yM → evWheel(-3),ESC[<65;x;ym → evWheel(+3);
// 按键/拖拽事件(0/32/64 以外)整段吞掉;滚轮绝不变成 ↑↓ 进输入区。
func TestParserSGRWheel(t *testing.T) {
	p := newInputParser()
	evs := feedAll(t, p, "\x1b[<64;10;5M\x1b[<65;10;5m\x1b[<0;10;5M\x1b[<32;10;5M\x1b[<64;10;5m", "x\r")
	var wheels []int
	for _, e := range evs {
		if e.Kind == evWheel {
			wheels = append(wheels, e.Lines)
		}
	}
	if len(wheels) != 3 || wheels[0] != -3 || wheels[1] != 3 || wheels[2] != -3 {
		t.Fatalf("want wheel -3,+3,-3, got %v", wheels)
	}
	for _, e := range evs {
		if e.Kind == evUp || e.Kind == evDown {
			t.Fatal("滚轮不得出 ↑↓ 事件")
		}
	}
	if got := lines(evs); len(got) != 1 || got[0] != "x" {
		t.Fatalf("鼠标序列不得进缓冲, got %v", got)
	}
}

// 孤立 Esc(#33):EscArmed 判定 + TakeEsc 出事件;带后续字节则不是孤立。
func TestParserLoneEsc(t *testing.T) {
	p := newInputParser()
	feedAll(t, p, "\x1b")
	if !p.EscArmed() {
		t.Fatalf("lone esc should arm")
	}
	ev := p.TakeEsc()
	if ev == nil || ev.Kind != evEsc {
		t.Fatalf("want evEsc, got %+v", ev)
	}
	p2 := newInputParser()
	feedAll(t, p2, "\x1b[")
	if p2.EscArmed() {
		t.Fatalf("esc+[ should not arm lone esc")
	}
}
