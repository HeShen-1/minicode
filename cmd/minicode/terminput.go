// 终端输入解析(#24 / v3 编辑器):把 cbreak 模式下的字节流还原成「行 / 编辑 /
// 光标移动 / 历史搜索 / 权限模态按键」事件。
// 手写轻量 ANSI 处理,不引 TUI 框架:REPL 的信号/行源/confirm 结构不动。
//
// 认识的序列:
//   - Shift+Tab:  ESC [ Z
//   - 粘贴开始:   ESC [ 200 ~  …  粘贴结束: ESC [ 201 ~
//     包裹内容整块进编辑缓冲,内部换行不是 Enter——多行粘贴不被逐行执行;
//   - Enter:      \r 或 \n(\r 后紧跟的 \n 吞掉,防把 Enter 发成 \r\n 的终端双提交);
//   - 方向键 / Home / End / Delete / PageUp / PageDown;
//   - Shift/Alt+Enter:ESC CR、CSI 27;2;13~ / CSI 27;3;13~、CSI 13;2u / 13;3u;
//   - Ctrl-A/E/W/U/K(行编辑)、Ctrl-R(反向搜索)、Ctrl-O(展开工具输出)、
//     Ctrl-C(#41 分级)、Ctrl-L(整屏重画)。
//
// 本类型是纯状态机:feed 进字节,出事件,回显由事件携带、调用方决定往哪写——
// 测试不需要真终端。rich=false 时保持历史「只在末尾追加」语义,行模式字节不变;
// rich=true(alt-screen 输入框)才开放光标移动与软换行。
package main

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// evKind 输入事件的种类。
type evKind int

const (
	evEcho          evKind = iota // Text:已进缓冲的可见文本(含粘贴块),调用方负责回显
	evErase                       // Text:退格的回显抹除序列(按被删 rune 的显示宽度构造;rich 模式空)
	evLine                        // Text:提交的一行(含粘贴进来的内嵌换行)
	evShiftTab                    // Shift+Tab:权限档位循环(#24)
	evTab                         // Tab:斜杠命令补全(#31 实机反馈);绝不进缓冲
	evEOF                         // 空行上的 Ctrl-D:输入流结束(同非 TTY 路径的 EOF)
	evUp                          // ↑:菜单导航 / 历史 / 多行上移
	evDown                        // ↓:同上
	evLeft                        // ←:查看器切页 / 数轴 / 光标左移
	evRight                       // →:同上
	evHome                        // Home / Ctrl-A
	evEnd                         // End / Ctrl-E
	evDelete                      // Delete 键 / Ctrl-D 非空
	evChanged                     // 缓冲内容已改(删除/剪切),rich 模式整框重画
	evMove                        // 光标已动,rich 模式整框重画
	evCtrlO                       // Ctrl-O:展开/收起最近一次工具输出
	evCtrlR                       // Ctrl-R:进入/继续反向搜索
	evSearchQuery                 // Text:搜索词已变
	evSearchNext                  // Ctrl-R:向更旧一条跳
	evSearchAccept                // ⏎:采用当前匹配
	evSearchCancel                // Esc:还原搜索前草稿
	evKey                         // 权限模态:可打印键(Text),不进缓冲
	evPageUp                      // PageUp:对话回看(alt-screen 固定布局)
	evPageDown                    // PageDown:回到实时
	evWheel                       // 鼠标滚轮(Lines<0 上翻 / >0 下翻):只滚动、绝不进输入区
	evEsc                         // 孤立 Esc(30ms 判定):收起菜单/取消搜索/拒绝/打断
	evCtrlC                       // Ctrl-C:#41 分级(取消层/打断/清空/两段式退出),非 ISIG 信号
	evCtrlL                       // Ctrl-L:#41 整屏重画(header/滚动区/输入框/状态行)
	evHelp                        // ?(#42):空缓冲时打开快捷键面板;非空时 ? 是普通字符
	evWordLeft                    // Alt+B:光标左移一词(#45)
	evWordRight                   // Alt+F:光标右移一词(#45)
	evWordDelete                  // Alt+D:删右侧一词(#45)
	evWordBackspace               // Alt+Backspace:删左侧一词(#45)
	evUndo                        // Ctrl-/ (Ctrl-_):撤销(#45)
	evRedo                        // Alt+/:重做(#45)
	evEditor                      // Ctrl+G:外部编辑器改写缓冲(#45)
	evTodo                        // Ctrl+T:#47:todo 全屏面板
	evPasteImage                  // 粘贴图片:读系统剪贴板落临时文件,插入 @ 引用(startPaste 探测或 Ctrl-V)
)

// inputEvent 是解析器的一个输出事件。Kind 判别,Text 只在部分事件有值。
type inputEvent struct {
	Kind    evKind
	Text    string // 事件主文本(evLine 为完整原文)
	Display string // evLine 的折叠展示(chip 标签);空 = 同 Text
	Lines   int    // evWheel:滚动行数(<0 上翻),其余种类为 0
	// evLine 专用:提交行尚未定型(同批里前方有未派发的 evPasteImage,@ 引用
	// 要先插进缓冲);dispatch 时经 parser.takeLine 取最终文本。
	held bool
}

// pasteStart/pasteEnd 是 bracketed paste 的起止标记(xterm 约定)。
const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// maxPasteRunes 单次粘贴的字数上限:终端漏发结束标记时兜底,
// 不让一次故障把之后所有输入都吞进粘贴。至少 1M rune(远超 100KB),
// 正常长粘贴不会因这个保险丝被截断(#36)。
const maxPasteRunes = 1_000_000

// maxEscLen 单个转义序列的最长字节数:垃圾字节流不会把解析器挂在 esc 态。
const maxEscLen = 32

// searchInput 是 Ctrl-R 反向搜索的按键缓冲:搜索词由主循环拿去查历史。
type searchInput struct {
	query []rune
}

// inputParser 是行装配状态机:编辑缓冲 + 光标 + 粘贴态 + 未处理字节尾。
// feed 可任意分块,半个转义序列 / 半个多字节 rune 留在 pend 等下一块。
type inputParser struct {
	buf     editBuffer // 当前编辑缓冲 + 光标
	inPaste bool       // 收到 \x1b[200~ 后为真:换行不再是 Enter
	pend    []byte     // 尚未消费的字节(可能半个序列/半个 rune)
	skipNL  bool       // 刚以 \r 提交:紧随的 \n 吞掉
	rich    bool       // alt-screen 输入框:开放光标移动/软换行
	modal   bool       // 权限模态:可打印键走 evKey,不进缓冲
	search  *searchInput
	foldMin int // #40:粘贴折叠阈值(<=0 关闭);0 值由 parser 默认补齐为 5

	pasteImage string // [ui].paste_image:off|key|auto;auto 时每次粘贴开始先探剪贴板
	// #64 图片粘贴:已产生、尚未派发的 evPasteImage 数 / 是否有提交行因此未定型。
	// 解析整批在前、派发在后:同批里 Ctrl-V 或粘贴标记在 Enter 之前,派发时
	// @ 引用才插进缓冲,enter() 不能提前把文本取走。见 takeLine。
	pasteImagePending int
	lineHeld          bool
	// 读剪贴板落文件的实现(测试注入;nil = 真实现 pasteImage)。放 parser 而非
	// lineSource:PasteImage 在锁内跑,注入点要跟着锁走。
	pasteImageFn func() (path, ext, srcPath string, err error)

	keyActions map[string]keyBehavior // #56:[keys] 规范键序列 → 行为;nil = 全默认
}

// defaultPasteFoldMin 粘贴折叠默认阈值(#40);配置 [ui].paste_fold_min_lines
// 显式写 0 才关闭(newInputParser 造出来时按默认值,配置注入 0 走 SetPasteFoldMin)。
const defaultPasteFoldMin = 5

// newInputParser 造一个空解析器。
func newInputParser() *inputParser { return &inputParser{foldMin: defaultPasteFoldMin} }

// SetPasteFoldMin #40:注入折叠阈值;负数夹到 0(关闭)。
func (p *inputParser) SetPasteFoldMin(n int) {
	if n < 0 {
		n = 0
	}
	p.foldMin = n
}

// Text 当前缓冲全文(原文展开;粘贴 chip 还原为完整内容)。
func (p *inputParser) Text() string { return p.buf.Text() }

// View 当前缓冲的展示形态与展示光标(chip 折叠成标签,#40)。
func (p *inputParser) View() (string, int) { return p.buf.View() }

// Cursor 当前光标(rune 下标)。
func (p *inputParser) Cursor() int { return p.buf.Cursor() }

// SetText 整块换缓冲(历史导航/搜索采用);cur < 0 = 末尾。
func (p *inputParser) SetText(s string, cur int) { p.buf.SetText(s, cur) }

// #45 词移动与撤销(编辑器事件经 parser 落到 editBuffer)。
func (p *inputParser) WordLeft() bool        { return p.buf.WordLeft() }
func (p *inputParser) WordRight() bool       { return p.buf.WordRight() }
func (p *inputParser) DeleteWordRight() bool { return p.buf.DeleteWordRight() }
func (p *inputParser) DeleteWordLeft() bool  { return p.buf.DeleteWordLeft() }
func (p *inputParser) Undo() bool            { return p.buf.Undo() }
func (p *inputParser) Redo() bool            { return p.buf.Redo() }

// ClearBuffer 清空编辑缓冲。
func (p *inputParser) ClearBuffer() { p.buf.Clear() }

// SetRich 切换富编辑模式(alt-screen 输入框装配/退出)。
func (p *inputParser) SetRich(v bool) { p.rich = v }

// SetModal 切换权限模态按键模式。
func (p *inputParser) SetModal(v bool) { p.modal = v }

// StartSearch 进入 Ctrl-R 反向搜索。
func (p *inputParser) StartSearch() { p.search = &searchInput{} }

// StopSearch 退出搜索模式(采用/取消后)。
func (p *inputParser) StopSearch() { p.search = nil }

// Searching 报告是否在搜索模式。
func (p *inputParser) Searching() bool { return p.search != nil }

// SearchQuery 当前搜索词。
func (p *inputParser) SearchQuery() string {
	if p.search == nil {
		return ""
	}
	return string(p.search.query)
}

// feed 处理一块终端字节,返回按序产生的事件。
func (p *inputParser) feed(data []byte) []inputEvent {
	p.pend = append(p.pend, data...)
	var evs []inputEvent
	for len(p.pend) > 0 {
		n, ev := p.step()
		if n == 0 {
			break // 半截序列/半截 rune:等下一块
		}
		if ev != nil {
			evs = append(evs, *ev)
		}
		p.pend = p.pend[n:]
	}
	return evs
}

// step 消费 pend 开头的一个「单元」:一个控制键、一个完整转义序列、一个 rune
// 或粘贴内容的一整段。返回消耗字节数(0 = 数据不足,等下一块)与事件(可为 nil)。
func (p *inputParser) step() (int, *inputEvent) {
	if p.search != nil {
		return p.stepSearch()
	}
	if p.modal {
		return p.stepModal()
	}
	if p.inPaste {
		return p.stepPaste()
	}
	b := p.pend[0]
	if p.skipNL && b == '\n' { // \r 后紧跟的 \n:同一次 Enter,吞掉
		p.skipNL = false
		return 1, nil
	}
	p.skipNL = false // 任何其他字节都打断 \r\n 配对
	switch {
	case b == 0x1b:
		return p.stepEscape()
	case b == '\r': // Enter(#40):行尾 \ 续行,否则提交一行
		return 1, p.enter()
	case b == '\n': // Ctrl-J(#40):与 Shift/Alt+Enter 同一换行路径,不是 Enter
		return 1, p.newline()
	case b == 0x7f || b == 0x08: // 退格
		return 1, p.erase()
	case b == '\t': // Tab:补全事件,不进缓冲(制表符混进缓冲会炸框排版)
		return 1, &inputEvent{Kind: evTab}
	case b < 0x20:
		// Ctrl 组合键:裸字节与 kitty CSI u(见 modsKeyEvent)共用同一分发,
		// 两条到达路径的行为永远一致(评审修复 #3 的核心约束)。
		if ev := p.configured(ctrlSpec(b)); ev != nil {
			return 1, ev
		}
		return 1, p.ctrlEvent(b)
	default: // 可见字节:按 rune 解码(跨块半截留到下次)
		r, size := utf8.DecodeRune(p.pend)
		if r == utf8.RuneError && size == 1 {
			if runePrefixIncomplete(p.pend) {
				return 0, nil // 合法首字节、后半截还没到:等下一块
			}
			// 非法字节(0xC0/0xC1/0xF5-0xFF 或续字节已坏):丢一个字节重同步。
			// 单个坏字节绝不永久挂起解析器(Review #4)。
			return 1, nil
		}
		if ev := p.configured(runeSpec(r)); ev != nil { // #56:可打印键也可配置
			return size, ev
		}
		if (r == '?' || r == '？') && p.buf.Len() == 0 && p.rich { // #42:空缓冲 ?/？ = 快捷键面板
			return size, &inputEvent{Kind: evHelp}
		}
		p.buf.Insert(string(r))
		return size, &inputEvent{Kind: evEcho, Text: string(r)}
	}
}

// ctrlEvent 控制字节的统一分发(裸 Ctrl 键与 kitty CSI u 的 ctrl+key 都走这里)。
// 未绑定的控制字节返回 nil = 吞掉。
func (p *inputParser) ctrlEvent(b byte) *inputEvent {
	if ev := p.configured(ctrlSpec(b)); ev != nil {
		return ev
	}
	switch b {
	case 0x03: // Ctrl-C(#41):ISIG 已关,作为分级事件交给 dispatch
		return &inputEvent{Kind: evCtrlC}
	case 0x0c: // Ctrl-L(#41):整屏重画信号,不进缓冲
		return &inputEvent{Kind: evCtrlL}
	case 0x1f: // Ctrl-/(Ctrl-_)(#45):撤销
		return &inputEvent{Kind: evUndo}
	case 0x07: // Ctrl-G(#45):外部编辑器改写缓冲
		return &inputEvent{Kind: evEditor}
	case 0x16: // Ctrl-V:粘贴图片(默认键位;[keys] 可改绑,这里是未装键位表时的兜底)
		return actionBehaviors["paste_image"](p)
	case 0x04: // Ctrl-D:空行 = EOF,非空 = 删字(readline 语义)
		if p.buf.Len() == 0 {
			return &inputEvent{Kind: evEOF}
		}
		if p.rich {
			if p.buf.Delete() {
				return &inputEvent{Kind: evChanged}
			}
			return nil
		}
		return p.erase()
	case 0x01: // Ctrl-A
		if p.rich && p.buf.MoveHome() {
			return &inputEvent{Kind: evMove}
		}
		return nil
	case 0x05: // Ctrl-E
		if p.rich && p.buf.MoveEnd() {
			return &inputEvent{Kind: evMove}
		}
		return nil
	case 0x0b: // Ctrl-K
		if p.rich && p.buf.KillToEnd() {
			return &inputEvent{Kind: evChanged}
		}
		return nil
	case 0x15: // Ctrl-U
		if p.rich && p.buf.KillToStart() {
			return &inputEvent{Kind: evChanged}
		}
		return nil
	case 0x17: // Ctrl-W
		if p.rich && p.buf.KillWord() {
			return &inputEvent{Kind: evChanged}
		}
		return nil
	case 0x0f: // Ctrl-O:展开工具输出(有无 alt-screen 由 dispatch 决定)
		return &inputEvent{Kind: evCtrlO}
	case 0x14: // Ctrl-T:#47:todo 全屏面板,交给主循环(它有 screen)
		return &inputEvent{Kind: evTodo}
	case 0x12: // Ctrl-R:反向搜索(仅富编辑)
		if p.rich {
			return &inputEvent{Kind: evCtrlR}
		}
		return nil
	}
	return nil
}

// altEvent Alt+键的统一分发(ESC 前缀与 kitty CSI u 的 alt+key 都走这里)。
// code 是键的 unicode 码点;未绑定返回 nil = 吞掉。
func (p *inputParser) altEvent(code rune) *inputEvent {
	if ev := p.configured(altSpec(code)); ev != nil {
		return ev
	}
	switch code {
	case 'b': // Alt+B
		return &inputEvent{Kind: evWordLeft}
	case 'f': // Alt+F
		return &inputEvent{Kind: evWordRight}
	case 'd': // Alt+D
		return &inputEvent{Kind: evWordDelete}
	case 0x7f, 0x08: // Alt+Backspace
		return &inputEvent{Kind: evWordBackspace}
	case 0x1f, '/': // Alt+/ (重做)
		return &inputEvent{Kind: evRedo}
	}
	return nil
}

// modsKeyEvent 把「keycode + kitty 修饰值」还原成内部事件(kitty CSI u 与
// xterm modifyOtherKeys 的公共映射)。mods 是 kitty 编码:1+位掩码
// (shift=1→"2"、alt=2→"3"、ctrl=4→"5");1 或缺省 = 无修饰。
// 返回 nil = 无绑定,整段吞掉。
//
// 评审修复(#36 的暗坑):termproto 开了 kitty disambiguate 后,Esc/Ctrl/Alt
// 组合在 kitty/ghostty/wezterm/foot/iTerm2 里不再发裸字节,而是 CSI u 形式
// ——此前只认 Shift/Alt+Enter 两种,主屏 Esc、Ctrl+C/L/G、Alt+B/F/D 全部
// 静默失效。这里把常见组合映射回与裸字节同一套事件词汇。
func (p *inputParser) modsKeyEvent(code, mods int) *inputEvent {
	if mods < 1 {
		mods = 1 // 防御:0 视为无修饰
	}
	mask := mods - 1
	shift, alt, ctrl := mask&1 != 0, mask&2 != 0, mask&4 != 0
	switch {
	case !shift && !alt && !ctrl:
		if code == 27 {
			return &inputEvent{Kind: evEsc} // kitty disambiguate 下的 Esc 键
		}
		return nil // 可打印键不带修饰按文本到达,CSI u 形式无绑定
	case shift && !alt && !ctrl:
		switch code {
		case 13:
			return p.newline() // Shift+Enter(#40 同一路径)
		case 9:
			return &inputEvent{Kind: evShiftTab}
		}
		return nil
	case alt && !shift && !ctrl:
		if code == 13 {
			return p.newline() // Alt+Enter
		}
		return p.altEvent(rune(code))
	case ctrl && !shift && !alt:
		switch code {
		case 9, 10, 13:
			return nil // Tab/Enter 的 ctrl 变体无绑定:吞,不与原生字节路径抢
		case 47:
			// Ctrl+/:裸字节与 Ctrl+O 同折叠为 0x0f 不可分;CSI u 保留了码点,
			// 这里按 #45 的键位定义直接给撤销。
			return &inputEvent{Kind: evUndo}
		}
		return p.ctrlEvent(byte(code & 0x1f))
	}
	return nil // 组合修饰(shift+ctrl 等)无绑定
}

// kittyKey 解析 kitty CSI u 参数(keycode[;mods[;event]])。
func (p *inputParser) kittyKey(params string) *inputEvent {
	f := strings.Split(params, ";")
	if f[0] == "" {
		return nil
	}
	code, err := strconv.Atoi(f[0])
	if err != nil {
		return nil
	}
	mods := 1
	if len(f) > 1 && f[1] != "" {
		if m, err := strconv.Atoi(f[1]); err == nil {
			mods = m
		}
	}
	// 第三段(event types/alternate keys)只在更高标志位才出现,忽略。
	return p.modsKeyEvent(code, mods)
}

// momKey 解析 xterm modifyOtherKeys 的 CSI 27;<mods>;<code>~ 形式。
func (p *inputParser) momKey(params string) *inputEvent {
	f := strings.Split(params, ";")
	if len(f) != 3 {
		return nil
	}
	mods, err1 := strconv.Atoi(f[1])
	code, err2 := strconv.Atoi(f[2])
	if err1 != nil || err2 != nil {
		return nil
	}
	return p.modsKeyEvent(code, mods)
}

// stepSearch 处理 Ctrl-R 搜索模式:可打印字符进搜索词,⏎ 采用,Esc 取消,
// Ctrl-R 继续向更旧一条跳;方向键等其余按键吞掉(不污染搜索词)。
func (p *inputParser) stepSearch() (int, *inputEvent) {
	b := p.pend[0]
	switch {
	case b == 0x1b:
		n, ev := p.stepEscape()
		// Esc 与 Ctrl+C(kitty CSI u 形式)都是取消;裸 0x03 在下面单列,两条路径语义一致。
		if ev != nil && (ev.Kind == evEsc || ev.Kind == evCtrlC) {
			return n, &inputEvent{Kind: evSearchCancel}
		}
		return n, nil
	case b == '\r' || b == '\n':
		if p.skipNL && b == '\n' {
			p.skipNL = false
			return 1, nil
		}
		p.skipNL = b == '\r'
		return 1, &inputEvent{Kind: evSearchAccept}
	case b == 0x7f || b == 0x08:
		if len(p.search.query) > 0 {
			p.search.query = p.search.query[:len(p.search.query)-1]
		}
		return 1, &inputEvent{Kind: evSearchQuery, Text: string(p.search.query)}
	case b == 0x12: // Ctrl-R:继续向更旧一条
		return 1, &inputEvent{Kind: evSearchNext}
	case b == 0x03: // Ctrl-C:取消搜索(ISIG 正常时走信号)
		return 1, &inputEvent{Kind: evSearchCancel}
	case b < 0x20:
		return 1, nil
	default:
		r, size := utf8.DecodeRune(p.pend)
		if r == utf8.RuneError && size == 1 {
			if runePrefixIncomplete(p.pend) {
				return 0, nil
			}
			return 1, nil
		}
		p.search.query = append(p.search.query, r)
		return size, &inputEvent{Kind: evSearchQuery, Text: string(p.search.query)}
	}
}

// stepModal 处理权限模态:可打印键出 evKey 供 y/a/n 直按,方向键照常,
// ⏎ 出 evLine,Esc 出 evEsc;所有键都不进编辑缓冲。
func (p *inputParser) stepModal() (int, *inputEvent) {
	b := p.pend[0]
	switch {
	case b == 0x1b:
		n, ev := p.stepEscape()
		// 模态里 Ctrl+C = 取消当前层(等同 Esc,#41);kitty CSI u 形式在此对齐。
		if ev != nil && (ev.Kind == evEsc || ev.Kind == evCtrlC) {
			return n, &inputEvent{Kind: evEsc}
		}
		// 导航类事件原样放行:dispatchPermission 靠 ↑↓←→ 移动选中项、
		// Shift+Tab 交给 pickMode 切档。此前一律吞成 nil——弹窗里方向键
		// 全无反应,只有 y / Esc / ⏎ 有效(实机 Ghostty 反馈)。
		// 其余(粘贴标记、Alt 组合、Home/End 等编辑类)仍吞掉,不进缓冲。
		switch evKindOf(ev) {
		case evUp, evDown, evLeft, evRight, evShiftTab:
			return n, ev
		}
		return n, nil
	case b == '\r' || b == '\n':
		if p.skipNL && b == '\n' {
			p.skipNL = false
			return 1, nil
		}
		p.skipNL = b == '\r'
		return 1, &inputEvent{Kind: evLine}
	case b == 0x03:
		return 1, &inputEvent{Kind: evEsc}
	case b < 0x20:
		return 1, nil
	default:
		r, size := utf8.DecodeRune(p.pend)
		if r == utf8.RuneError && size == 1 {
			if runePrefixIncomplete(p.pend) {
				return 0, nil
			}
			return 1, nil
		}
		return size, &inputEvent{Kind: evKey, Text: string(r)}
	}
}

// evKindOf 取事件种类(nil 安全):switch 里判别用。
func evKindOf(ev *inputEvent) evKind {
	if ev == nil {
		return -1
	}
	return ev.Kind
}

// utf8SeqLen 报告以 b 为首字节的 UTF-8 序列总长;非合法首字节返回 -1
// (0x80-0xBF 续字节、0xC0/0xC1 过长编码、0xF5-0xFF 超出 Unicode 范围)。
func utf8SeqLen(b byte) int {
	switch {
	case b < 0x80:
		return 1
	case b < 0xC2:
		return -1
	case b < 0xE0:
		return 2
	case b < 0xF0:
		return 3
	case b < 0xF5:
		return 4
	default:
		return -1
	}
}

// runePrefixIncomplete 报告 pend 开头是否「合法 rune 的未完前缀」:
// 首字节是合法 lead、序列还没攒够、且已到达的后续字节都还是合法续字节。
func runePrefixIncomplete(pend []byte) bool {
	n := utf8SeqLen(pend[0])
	if n <= 1 || len(pend) >= n {
		return false
	}
	for _, c := range pend[1:] {
		if c < 0x80 || c > 0xBF {
			return false
		}
	}
	return true
}

// stepPaste 处理粘贴态:找到完整结束标记则整块收编并退出粘贴;没找到则
// 收编安全部分(留住可能是半截结束标记的尾巴)。返回值语义同 step。
func (p *inputParser) stepPaste() (int, *inputEvent) {
	if i := bytes.Index(p.pend, []byte(pasteEnd)); i >= 0 {
		p.inPaste = false
		return i + len(pasteEnd), p.addPaste(p.pend[:i])
	}
	hold := 0
	for l := min(len(p.pend), len(pasteEnd)); l > 0; l-- {
		if bytes.HasSuffix(p.pend, []byte(pasteEnd[:l])) {
			hold = l
			break
		}
	}
	content := p.pend[:len(p.pend)-hold]
	if p.buf.Len() > maxPasteRunes { // 结束标记丢了:强收,别吞掉后续输入
		p.inPaste = false
	}
	return len(content), p.addPaste(content)
}

// addPaste 把一段粘贴内容归一换行(\r\n、\r → \n)后整块进缓冲,回显一次。
func (p *inputParser) addPaste(content []byte) *inputEvent {
	s := bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
	s = bytes.ReplaceAll(s, []byte("\r"), []byte("\n"))
	// 粘贴内容里混入的开始标记不是文本:剥掉,免得裸 ESC 序列污染缓冲/回显。
	// 结束标记由 stepPaste 当作分隔符消费,不会走到这里(#36)。
	s = bytes.ReplaceAll(s, []byte(pasteStart), nil)
	if len(s) == 0 {
		return nil
	}
	text := string(s)
	if shouldFoldPaste(text, p.foldMin) {
		chip := p.buf.addChip(text)
		return &inputEvent{Kind: evEcho, Text: chip.label()}
	}
	p.buf.Insert(text)
	return &inputEvent{Kind: evEcho, Text: text}
}

// sgrWheel 解析 SGR 鼠标编码 ESC[<btn;col;row M|m 的参数部分:btn 64 = 滚轮上,
// 65 = 滚轮下,各出 evWheel(wheelLines 行);别的按钮/拖拽返回 nil(吞掉,不出事件)。
// 滚轮与方向键分开成事件种类,是刻意的:终端在 alt-screen 下默认把滚轮
// 合成 ↑↓,曾导致滚动一下就切换输入区的历史命令。
func sgrWheel(params string, final byte) *inputEvent {
	if final != 'M' && final != 'm' {
		return nil
	}
	btn, _, _ := strings.Cut(strings.TrimPrefix(params, "<"), ";")
	switch btn {
	case "64":
		return &inputEvent{Kind: evWheel, Lines: -wheelLines}
	case "65":
		return &inputEvent{Kind: evWheel, Lines: wheelLines}
	}
	return nil
}

// wheelLines 滚轮一格滚几行:与主流终端默认的 3 行一致。
const wheelLines = 3

// stepEscape 解析 ESC 开头的序列:认识 Shift+Tab、粘贴起止、方向/Home/End/
// Delete/PageUp/PageDown、Shift/Alt+Enter;其余整段吞掉。
func (p *inputParser) stepEscape() (int, *inputEvent) {
	if len(p.pend) < 2 {
		return 0, nil // 只有 ESC:等下一个字节
	}
	if p.pend[1] == '\r' || p.pend[1] == '\n' { // Alt+Enter
		return 2, p.newline()
	}
	switch p.pend[1] {
	case '[': // CSI:攒到终止字节(@~)
		for i := 2; i < len(p.pend); i++ {
			if p.pend[i] < 0x40 || p.pend[i] > 0x7e {
				continue
			}
			params := string(p.pend[2:i])
			final := p.pend[i]
			if strings.HasPrefix(params, "<") { // SGR 鼠标:只认滚轮 64/65,其余(按键/拖拽)整段吞掉
				return i + 1, sgrWheel(params, final)
			}
			if ev := p.configured(csiSpec(final, params)); ev != nil { // #56:CSI 键位可配置
				return i + 1, ev
			}
			switch {
			case final == 'Z': // ESC [ Z = Shift+Tab(#24)
				return i + 1, &inputEvent{Kind: evShiftTab}
			case final == 'A' && params == "":
				return i + 1, &inputEvent{Kind: evUp}
			case final == 'B' && params == "":
				return i + 1, &inputEvent{Kind: evDown}
			case final == 'C' && params == "":
				return i + 1, &inputEvent{Kind: evRight}
			case final == 'D' && params == "":
				return i + 1, &inputEvent{Kind: evLeft}
			case final == 'H':
				return i + 1, &inputEvent{Kind: evHome}
			case final == 'F':
				return i + 1, &inputEvent{Kind: evEnd}
			case final == 'u':
				return i + 1, p.kittyKey(params) // kitty CSI u:通用键+修饰解析(评审修复)
			case final == '~' && strings.HasPrefix(params, "27;"):
				return i + 1, p.momKey(params) // xterm modifyOtherKeys 的 27;<mods>;<code>
			case final == '~' && (params == "1" || params == "7"):
				return i + 1, &inputEvent{Kind: evHome}
			case final == '~' && (params == "4" || params == "8"):
				return i + 1, &inputEvent{Kind: evEnd}
			case final == '~' && params == "3":
				return i + 1, &inputEvent{Kind: evDelete}
			case final == '~' && params == "5":
				return i + 1, &inputEvent{Kind: evPageUp}
			case final == '~' && params == "6":
				return i + 1, &inputEvent{Kind: evPageDown}
			case final == '~' && params == "200":
				return i + 1, p.startPaste()
			default: // 其余方向键/功能键:吞掉
				return i + 1, nil
			}
		}
		if len(p.pend) > maxEscLen {
			return len(p.pend), nil
		}
		return 0, nil
	case 'O': // SS3
		if len(p.pend) < 3 {
			return 0, nil
		}
		// #56 评审补:SS3(应用键盘模式)与 CSI 走同一配置出口——改了键位后
		// SS3 终端的方向/Home/End 不能还按死表分发,配置了却部分失效。
		if ev := p.configured(csiSpec(p.pend[2], "")); ev != nil {
			return 3, ev
		}
		switch p.pend[2] {
		case 'A':
			return 3, &inputEvent{Kind: evUp}
		case 'B':
			return 3, &inputEvent{Kind: evDown}
		case 'C':
			return 3, &inputEvent{Kind: evRight}
		case 'D':
			return 3, &inputEvent{Kind: evLeft}
		case 'H':
			return 3, &inputEvent{Kind: evHome}
		case 'F':
			return 3, &inputEvent{Kind: evEnd}
		}
		return 3, nil
	default: // ESC + 单字节(Alt 键一类)
		if ev := p.altEvent(rune(p.pend[1])); ev != nil {
			return 2, ev
		}
		return 2, nil
	}
}

// enter 处理 Enter(#40):行尾 \ 吃掉后续行,否则提交。提交事件携带完整原文
// (Text)与折叠展示(Display)两份,回显可折叠而落盘/模型拿全文。
func (p *inputParser) enter() *inputEvent {
	p.skipNL = true
	if p.consumeContinuation() {
		if p.rich {
			return &inputEvent{Kind: evEcho, Text: "\n"}
		}
		return &inputEvent{Kind: evEcho, Text: "\b \b\n"} // 行模式:抹掉 \ 再换行
	}
	if p.pasteImagePending > 0 { // 前方还有未派发的图片事件:缓冲留给它们插 @ 引用
		p.lineHeld = true
		return &inputEvent{Kind: evLine, held: true}
	}
	text := p.buf.Text()
	display, _ := p.buf.View()
	p.buf.Clear()
	return &inputEvent{Kind: evLine, Text: text, Display: display}
}

// consumeContinuation 吃掉行尾续行符 \(#40):仅当光标前一个 rune 是 \ 且
// 光标在逻辑行尾(后接 \n 或缓冲末)才生效。行中间的 \ 是普通字符。
func (p *inputParser) consumeContinuation() bool {
	b := &p.buf
	if b.cur == 0 || b.runes[b.cur-1] != '\\' {
		return false
	}
	if b.cur < len(b.runes) && b.runes[b.cur] != '\n' {
		return false
	}
	if !b.Backspace() {
		return false
	}
	b.Insert("\n")
	return true
}

// newline 在富编辑模式插入换行(Ctrl-J / Shift+Enter / Alt+Enter 同一路径,#40);
// 行模式没有多行渲染,吞掉不误提交。
func (p *inputParser) newline() *inputEvent {
	if !p.rich {
		return nil
	}
	p.buf.Insert("\n")
	return &inputEvent{Kind: evEcho, Text: "\n"}
}
func (p *inputParser) erase() *inputEvent {
	if p.buf.Cursor() == 0 {
		return nil // 空缓冲/行首退格:no-op
	}
	var r rune
	if !p.rich {
		r = p.buf.runes[p.buf.Cursor()-1]
	}
	if !p.buf.Backspace() {
		return nil
	}
	if p.rich {
		return &inputEvent{Kind: evErase}
	}
	w := uniseg.StringWidth(string(r))
	if w < 1 {
		w = 1
	}
	bs := strings.Repeat("\b", w)
	return &inputEvent{Kind: evErase, Text: bs + strings.Repeat(" ", w) + bs}
}

// EscArmed 报告 pend 是否恰好攥着一个孤立 ESC:读循环据此做限期读判定。
func (p *inputParser) EscArmed() bool {
	return len(p.pend) == 1 && p.pend[0] == 0x1b
}

// TakeEsc 消费孤立 ESC(限期读超时后调用):出 evEsc 事件。
// 搜索模式里 Esc 的语义是取消搜索,直接给出对应事件(不再二次路由)。
func (p *inputParser) TakeEsc() *inputEvent {
	if !p.EscArmed() {
		return nil
	}
	p.pend = p.pend[:0]
	if p.search != nil {
		return &inputEvent{Kind: evSearchCancel}
	}
	return &inputEvent{Kind: evEsc}
}
