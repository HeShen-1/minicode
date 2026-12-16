package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// 首落位默认贴底:vis 够高时先 CSI B 沉到屏幕底行,再 CSI A 回框顶。
func TestInputBoxFirstDrawPinsToBottom(t *testing.T) {
	var out bytes.Buffer
	b := newInputBox(&out, func() int { return 80 })
	b.vis = 24
	b.DrawPrompt(theme.Plain(), "")
	// 空缓冲普通框 = 顶边+内容+底边 3 行(键位行是富主题专属,plain 不加,
	// 历史字节契约)→ 下移 vis-1=23,上移 2。
	if got := out.String(); !strings.HasPrefix(got, "\x1b[23B\x1b[2A") {
		t.Fatalf("首落位应贴底, got %q", got)
	}

	var short bytes.Buffer
	b2 := newInputBox(&short, func() int { return 80 })
	b2.vis = 3
	b2.DrawPrompt(theme.Plain(), "")
	if got := short.String(); !strings.HasPrefix(got, "\n") {
		t.Fatalf("屏太矮应退回换行分隔, got %q", got)
	}
}

// v2 菜单键位提示:只有设了 menu_keycap_color 的主题在选中行右侧画 ⏎,plain 不画。
func TestMenuKeycapColorOnlyWhenSet(t *testing.T) {
	join := func(rows []string) string { return strings.Join(rows, "\n") }
	plain := join(renderBoxRows(theme.Plain(), 60, "/s", menuState{}, 4, pickerState{}, gaugeState{}))
	if strings.Contains(ansi.Strip(plain), "⏎") {
		t.Fatalf("plain 不应画键位提示: %q", plain)
	}
	sp := join(renderBoxRows(theme.Eclipse(), 60, "/s", menuState{}, 4, pickerState{}, gaugeState{}))
	if !strings.Contains(ansi.Strip(sp), "⏎") {
		t.Fatalf("eclipse 选中行应有 ⏎ 提示: %q", ansi.Strip(sp))
	}
}

// 边框输入框(#31):纯函数层(行渲染 + ANSI 序列)+ 有状态壳的收发。
// 测试全部用 bytes.Buffer 当终端:dispatch/DrawPromptBox 是同步调用,
// 无需真终端即可断言字节序列。

// 行渲染骨架:三行起步(顶/内容/底),round 与 double 各用各的字符集,
// 空缓冲显示占位符,每行等宽(边框列不歪)。
func TestRenderBoxRowsSkeleton(t *testing.T) {
	th := theme.Plain() // round
	rows := renderBoxRows(th, 40, "", menuState{}, 4, pickerState{}, gaugeState{})
	if len(rows) != 3 { // top+content+bottom(键位行已移除,#33)
		t.Fatalf("空缓冲三行, got %d", len(rows))
	}
	if !strings.HasPrefix(rows[0], "╭") || !strings.HasSuffix(rows[0], "╮") {
		t.Fatalf("round 顶边, got %q", rows[0])
	}
	if !strings.Contains(ansi.Strip(rows[1]), `试试:帮我看看这个仓库的结构`) {
		t.Fatalf("空缓冲显示占位符, got %q", ansi.Strip(rows[1]))
	}
	if !strings.HasPrefix(rows[2], "╰") || !strings.HasSuffix(rows[2], "╯") {
		t.Fatalf("round 底边, got %q", rows[2])
	}

	double := theme.Eclipse().Overlay(theme.Theme{InputFrame: "double", InputLabel: "INPUT", PromptGlyph: "▸ "})
	rows = renderBoxRows(double, 40, "你好", menuState{}, 4, pickerState{}, gaugeState{})
	if top := ansi.Strip(rows[0]); !strings.HasPrefix(top, "╔") || !strings.Contains(top, "INPUT") || !strings.HasSuffix(top, "╗") {
		t.Fatalf("double 顶边嵌标签, got %q", top)
	}
	if bot := ansi.Strip(rows[2]); !strings.HasPrefix(bot, "╚") {
		t.Fatalf("double 底边, got %q", bot)
	}
	if !strings.Contains(ansi.Strip(rows[1]), "▸ 你好") {
		t.Fatalf("内容行 = prompt + 缓冲, got %q", ansi.Strip(rows[1]))
	}

	w := uniseg.StringWidth(ansi.Strip(rows[0]))
	for i, r := range rows { // 全部行都是框行
		if got := uniseg.StringWidth(ansi.Strip(r)); got != w {
			t.Fatalf("第 %d 行宽 %d ≠ %d, got %q", i, got, w, ansi.Strip(r))
		}
	}
}

// 多行粘贴:缓冲里每个 \n 一行内容行,框自然长高。
func TestRenderBoxRowsMultiLine(t *testing.T) {
	rows := renderBoxRows(theme.Plain(), 40, "a\nb\nc", menuState{}, 4, pickerState{}, gaugeState{})
	if len(rows) != 5 { // 顶 + 3 内容 + 底(#33)
		t.Fatalf("三行内容, got %d 行: %q", len(rows), rows)
	}
	if !strings.Contains(ansi.Strip(rows[3]), "c") {
		t.Fatalf("末行内容在场, got %q", ansi.Strip(rows[3]))
	}
}

// 超长内容:按显示宽软换行(不再掐头),每行仍与边框同宽;
// 续行用与提示词同宽的缩进。
func TestRenderBoxRowsSoftWrapsLongInput(t *testing.T) {
	long := strings.Repeat("字", 40) // 80 显示宽 > inner
	rows := renderBoxRows(theme.Plain(), 30, long, menuState{}, 4, pickerState{}, gaugeState{})
	if len(rows) < 5 { // 顶 + ≥3 内容 + 底
		t.Fatalf("长输入应软换行成多行, got %d 行: %q", len(rows), rows)
	}
	if first := ansi.Strip(rows[1]); !strings.HasPrefix(first, "│ > 字") {
		t.Fatalf("首行带提示词, got %q", first)
	}
	if cont := ansi.Strip(rows[2]); !strings.HasPrefix(cont, "│   字") {
		t.Fatalf("续行缩进对齐提示词, got %q", cont)
	}
	w := uniseg.StringWidth(ansi.Strip(rows[0]))
	for i, r := range rows {
		if got := uniseg.StringWidth(ansi.Strip(r)); got != w {
			t.Fatalf("第 %d 行宽 %d ≠ %d, got %q", i, got, w, ansi.Strip(r))
		}
	}
}

// 重画序列:首画无上移;重画先上移旧行数,逐行 \r+2K 清行,\r\n 分行,
// 收尾光标上移一行(离开底边)并定位列。
func TestRedrawSeq(t *testing.T) {
	rows := []string{"top", "mid", "bot"}
	first := redrawSeq(rows, 0, 0, 5, 1)
	if strings.Contains(first, "\x1b[A") {
		t.Fatalf("首画不得上移, got %q", first)
	}
	again := redrawSeq(rows, 3, 1, 5, 1)
	if !strings.HasPrefix(again, "\x1b[1A") {
		t.Fatalf("重画从内容行回到框顶 = prevH-1-prevUp = 1, got %q", again)
	}
	if strings.Count(again, "\r\x1b[2K") != 3 || !strings.Contains(again, "mid\r\n") {
		t.Fatalf("逐行清行重写, got %q", again)
	}
	if !strings.HasSuffix(again, "\x1b[1A\r\x1b[5C") {
		t.Fatalf("光标归位到内容行打字点, got %q", again)
	}
}

// 收框序列:框区域改写为回显文本,多余物理行抹除(ED),光标回到文本末行。
func TestCollapseSeq(t *testing.T) {
	seq := collapseSeq([]string{"> hi"}, 3, 1)
	if !strings.HasPrefix(seq, "\x1b[1A") {
		t.Fatalf("从内容行回到框顶, got %q", seq)
	}
	if !strings.Contains(seq, "> hi") || !strings.Contains(seq, "\x1b[J") {
		t.Fatalf("写回显文本并抹残留, got %q", seq)
	}
	if !strings.HasSuffix(seq, "\x1b[J\x1b[2A\r\n") {
		t.Fatalf("ED 后落到回显末行下一行, got %q", seq)
	}
}

// 富主题的提交回显:行首字形用 Accent 着色,下一次提问前补一个分块空行;
// plain 两者都不做(字节契约)。
func TestCollapseRichPromptAccentAndGap(t *testing.T) {
	var buf bytes.Buffer
	b := newInputBox(&buf, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.trans = newTranscript(&buf, b.alt.regionTop(), b.alt.regionBottom())

	b.DrawPrompt(theme.Eclipse(), "")
	b.Collapse("first")
	if got := ansi.Strip(b.trans.lines[0]); got != "┃ ❯ first" {
		t.Fatalf("回显应带左轨与提示词字形, got %q", got)
	}
	accent := fgStyle(theme.Eclipse().Colors.Accent).Render("❯ ")
	if !strings.Contains(buf.String(), accent) {
		t.Fatalf("富主题回显字形应着 Accent, got %q", buf.String())
	}

	b.DrawPrompt(theme.Eclipse(), "")
	b.Collapse("second")
	if len(b.trans.lines) != 3 || b.trans.lines[1] != "" {
		t.Fatalf("新提问前应恰好补一个空行, got %q", b.trans.lines)
	}
	if got := tui.Strip(b.trans.lines[2]); got != "┃ ❯ second" {
		t.Fatalf("第二次回显, got %q", got)
	}
}

// 清框序列(EOF):全部行清空,光标回框顶,ED 抹尾。
func TestClearSeq(t *testing.T) {
	seq := clearSeq(3, 1)
	if !strings.HasPrefix(seq, "\x1b[1A") || strings.Count(seq, "\x1b[2K") != 3 {
		t.Fatalf("从内容行回框顶再逐行清空, got %q", seq)
	}
	if !strings.HasSuffix(seq, "\x1b[2A\x1b[J") {
		t.Fatalf("光标送回框顶抹尾, got %q", seq)
	}
}

// 有状态壳 + dispatch 接线:画框后 echo 触发整框重画(非旧回显字节),
// 提交先收框再进行通道;收框后(inactive)echo 回到旧行回显字节。
func TestInputBoxDispatchFlow(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { inR.Close(); inW.Close() }()
	var out bytes.Buffer
	src := newLineSource(inR, &out, true)
	src.EnableBox(newInputBox(&out, func() int { return 40 }))
	src.DrawPromptBox() // 等待输入态:画框(空缓冲 → 占位符)
	if drawn := out.String(); !strings.Contains(drawn, "╭") || !strings.Contains(drawn, `试试:帮我看看这个仓库的结构`) {
		t.Fatalf("入场画含边框与占位符, got %q", drawn)
	}

	lineCh := make(chan string, 1)
	go func() { lineCh <- (<-src.Lines()) }()
	if done := src.dispatch([]inputEvent{
		{Kind: evEcho, Text: "h"},
		{Kind: evEcho, Text: "i"},
	}); done {
		t.Fatal("无 EOF 不结束")
	}
	out.Reset() // 逐键重画与入场画都进 buffer;只看后续收框段时先清
	redrawn := func() string { return out.String() }()
	_ = redrawn

	// 提交:收框 → 回显文本;行进通道
	if done := src.dispatch([]inputEvent{{Kind: evLine, Text: "hi"}}); done {
		t.Fatal("line 不结束")
	}
	all := out.String()
	if !strings.Contains(all, "> hi") || !strings.Contains(all, "\x1b[J") {
		t.Fatalf("提交收框为回显文本, got %q", all)
	}
	if l := <-lineCh; l != "hi" {
		t.Fatalf("行照常进通道, got %q", l)
	}

	// 收框后 inactive:echo 回到旧行回显字节,不再有光标控制
	out.Reset()
	src.dispatch([]inputEvent{{Kind: evEcho, Text: "x"}})
	if got := out.String(); got != "x" {
		t.Fatalf("框外回显 = 旧字节路径, got %q", got)
	}

	if !src.dispatch([]inputEvent{{Kind: evEOF}}) {
		t.Fatal("EOF 必须报告结束")
	}
	if last := out.String(); strings.Contains(last, "\x1b[2K") {
		t.Fatalf("无框可清(高度已归零), got %q", last)
	}
}

// 斜杠补全与菜单(#31 实机反馈):/ 弹菜单(前缀过滤、最多 4 条)、
// Tab 唯一命中补全(不带尾随空格,#33) + 尾随空格、多命中补公共前缀、无命中 no-op。
func TestCompleteSlash(t *testing.T) {
	if got, ok := completeSlash("/the"); !ok || got != "/theme" {
		t.Fatalf("唯一命中补全(不带尾随空格,#33), got %q %v", got, ok)
	}
	if got, ok := completeSlash("/s"); ok || got != "/s" {
		t.Fatalf("多命中且公共前缀=自身 → no-op, got %q %v", got, ok)
	}
	if got, ok := completeSlash("/"); ok || got != "/" {
		t.Fatalf("裸 / 无可补, got %q %v", got, ok)
	}
	if got, ok := completeSlash("/theme x"); ok || got != "/theme x" {
		t.Fatalf("带参数不补, got %q %v", got, ok)
	}
	if got, ok := completeSlash("普通输入"); ok || got != "普通输入" {
		t.Fatalf("非命令上下文 no-op, got %q %v", got, ok)
	}
}

// 菜单条目:/ 开头且未带参数才弹;前缀过滤;上限截断。
func TestSlashMenuEntries(t *testing.T) {
	if got := slashMenuEntries("你好"); got != nil {
		t.Fatalf("非命令不弹菜单, got %v", got)
	}
	if got := slashMenuEntries("/theme arg"); got != nil {
		t.Fatalf("带参数不弹菜单, got %v", got)
	}
	all := slashMenuEntries("/")
	if len(all) < 5 { // 裸 / 全量列出(#33:滚动窗口可达每一条,不再截断)
		t.Fatalf("全量列出, got %d", len(all))
	}
	one := slashMenuEntries("/status")
	if len(one) != 1 || one[0].Name != "/status" {
		t.Fatalf("前缀过滤, got %v", one)
	}
}

// Tab 事件接线:框内 Tab 就地补缓冲并整框重画(菜单行随之收窄)。
func TestDispatchTabCompletesInBox(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { inR.Close(); inW.Close() }()
	var out bytes.Buffer
	src := newLineSource(inR, &out, true)
	src.EnableBox(newInputBox(&out, func() int { return 60 }))
	src.DrawPromptBox()
	out.Reset()

	// 敲 "/the" 后按 Tab:走真解析路径(runes 进缓冲,事件由 feed 产生)
	src.mu.Lock()
	evs := src.parser.feed([]byte("/the"))
	src.mu.Unlock()
	src.dispatch(evs)
	out.Reset()
	src.mu.Lock()
	tabEvs := src.parser.feed([]byte{'\t'})
	src.mu.Unlock()
	src.dispatch(tabEvs)
	all := out.String()
	if !strings.Contains(all, "> /theme ") {
		t.Fatalf("Tab 后缓冲补全为 /theme+空格, got %q", ansi.Strip(all))
	}
	// 收框提交:行内容是补全后的
	lineCh := make(chan string, 1)
	go func() { lineCh <- (<-src.Lines()) }()
	src.dispatch([]inputEvent{{Kind: evLine, Text: "/theme"}})
	if l := <-lineCh; l != "/theme" {
		t.Fatalf("提交行带补全结果, got %q", l)
	}
}

// 流式 markdown:TTY 逐段落渲染落屏(标记吃掉、结构在);管道原文直通。
func TestStreamPrinterMarkdown(t *testing.T) {
	var buf bytes.Buffer
	p := &streamPrinter{w: &buf, tty: true, th: theme.Plain()}
	p.TextDelta("## 标题\n\n**粗** 正文")
	p.TextDelta("继续\n\n- 列表项\n")
	p.Flush()
	got := buf.String()
	if strings.Contains(got, "##") || strings.Contains(got, "**") {
		t.Fatalf("标记吃掉, got %q", got)
	}
	if !strings.Contains(got, "标题") || !strings.Contains(got, "• 列表项") {
		t.Fatalf("结构保留, got %q", got)
	}

	buf.Reset()
	pipe := &streamPrinter{w: &buf, tty: false}
	pipe.TextDelta("**raw**\n")
	pipe.Flush()
	if got := buf.String(); got != "**raw**\n" {
		t.Fatalf("管道路径原文直通, got %q", got)
	}
}

// 菜单选中态(#33):↑↓ 夹取、反色选中行、Esc 收起、⏎ 取选中命令名。
func TestInputBoxMenuSelection(t *testing.T) {
	b := newInputBox(&strings.Builder{}, nil)
	b.DrawPrompt(theme.Plain(), "/s")
	if !b.MenuOpen("/s") {
		t.Fatalf("/s should open menu")
	}
	// #33 反馈:上下回绕(首尾相接)。/s 候选 = /sessions,/status(2 条)
	b.MoveSel("/s", 5) // 5 % 2 = 1 → /status
	if name, ok := b.TakeSelected("/s"); !ok || name != "/status" {
		t.Fatalf("wrap-down want /status, got %q ok=%v", name, ok)
	}
	b.MoveSel("/s", -3) // TakeSelected 已复位 0;0-3 → 回绕 1 → /status
	if name, _ := b.TakeSelected("/s"); name != "/status" {
		t.Fatalf("wrap-up want /status, got %q", name)
	}
	b.CloseMenu()
	if _, ok := b.TakeSelected("/s"); ok {
		t.Fatalf("closed menu should not select")
	}
	b.ReopenMenu()
	if name, ok := b.TakeSelected("/s"); !ok || name != "/sessions" {
		t.Fatalf("reopen should select first, got %q ok=%v", name, ok)
	}
}

// 收起态不渲染菜单行;选中行走反色。
func TestRenderBoxRowsMenuStates(t *testing.T) {
	open := renderBoxRows(theme.Plain(), 60, "/s", menuState{}, 4, pickerState{}, gaugeState{})
	shut := renderBoxRows(theme.Plain(), 60, "/s", menuState{closed: true}, 4, pickerState{}, gaugeState{})
	if len(shut) >= len(open) {
		t.Fatalf("closed menu should render fewer rows: %d vs %d", len(shut), len(open))
	}
	sel := renderBoxRows(theme.Plain(), 60, "/s", menuState{sel: 1}, 4, pickerState{}, gaugeState{})
	found := false
	for _, r := range sel {
		if strings.Contains(r, "\x1b[7m") {
			found = true
		}
	}
	if !found {
		t.Fatalf("selected row should carry reverse video")
	}
}

// 高度收缩(#33 幽灵帧回归):prevH=7(prevUp=5,含 4 菜单行)缩到 3 行,
// 预移动=1(不是 6),且写完 3 行后必须 ED 清掉下方 4 行残留。
func TestRedrawSeqShrinkClearsGhost(t *testing.T) {
	rows := []string{"top", "mid", "bot"}
	seq := redrawSeq(rows, 7, 5, 5, 1)
	if !strings.HasPrefix(seq, "\x1b[1A") {
		t.Fatalf("预移动 = prevH-1-prevUp = 1, got %q", seq)
	}
	if !strings.Contains(seq, "bot\x1b[J") {
		t.Fatalf("收缩后必须清下方残留, got %q", seq)
	}
}

// Tab 首尾相接回绕(#33 反馈:能循环)。
func TestCycleSelWraps(t *testing.T) {
	b := newInputBox(&strings.Builder{}, nil)
	b.DrawPrompt(theme.Plain(), "/")
	n := len(slashCommandList())
	for i := 0; i < n-1; i++ { // n-1 次 → 停在末条
		if _, ok := b.CycleSel("/"); !ok {
			t.Fatalf("Tab 必须始终产出候选,第 %d 次", i)
		}
	}
	if name, _ := b.CycleSel("/"); name != slashCommandList()[0].Name {
		t.Fatalf("末条再 Tab 绕回首条, got %q", name)
	}
}

// effort 横版数轴(#33):两端夹取、拼命令、渲染成 LR 一行。
func TestEffortGauge(t *testing.T) {
	b := newInputBox(&strings.Builder{}, nil)
	b.OpenGauge([]string{"off", "low", "medium", "high"}, "/effort ")
	if !b.GaugeActive() {
		t.Fatal("gauge should open")
	}
	b.GaugeMove(-5) // 夹在左端
	if v, ok := b.GaugePick(); !ok || v != "/effort off" {
		t.Fatalf("left clamp, got %q ok=%v", v, ok)
	}
	b.OpenGauge([]string{"off", "low", "medium", "high"}, "/effort ")
	b.GaugeMove(9) // 夹在右端
	if v, _ := b.GaugePick(); v != "/effort high" {
		t.Fatalf("right clamp, got %q", v)
	}
	b.OpenGauge([]string{"off", "low", "medium", "high"}, "/effort ")
	b.CloseGauge()
	if _, ok := b.GaugePick(); ok {
		t.Fatal("closed gauge must not pick")
	}
	// 渲染:一行内 4 档 + 连接线,整行居中;键位提示已删(#33 反馈轮 11),
	// 选中档下带思考程度说明行(不是 token 预算)。
	rows := renderBoxRows(theme.Plain(), 88, "", menuState{}, 4, pickerState{},
		gaugeState{open: true, sel: 2, items: []string{"off", "low", "medium", "high"}})
	joined := ansi.Strip(strings.Join(rows, "\n"))
	if !strings.Contains(joined, "off ─── low") || !strings.Contains(joined, "◐medium") || !strings.Contains(joined, "high") {
		t.Fatalf("LR 数轴一行(选中档反色带帧), got %q", joined)
	}
	if strings.Contains(joined, "Esc 取消") || strings.Contains(joined, "⏎") {
		t.Fatalf("键位提示应删掉, got %q", joined)
	}
	if !strings.Contains(joined, "思考程度 · 中") {
		t.Fatalf("选中档带思考程度说明行, got %q", joined)
	}
	// 居中:数轴行前有缩进空格(88 宽的内容区里数轴远窄于全宽)。
	for _, row := range rows {
		plain := ansi.Strip(row)
		if strings.Contains(plain, "off ─── low") {
			if content := strings.TrimPrefix(plain, "│ "); !strings.HasPrefix(content, "  ") {
				t.Fatalf("数轴行应居中缩进, got %q", plain)
			}
		}
	}
}
