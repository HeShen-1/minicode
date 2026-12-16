// keybind.go — [keys] 配置的运行时侧(#56):把 action → 键序列的映射变成
// parser 可消费的「规范键序列 → 行为」,并让键位表显示改后的键。
package main

import (
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/keybind"
	"github.com/HeShen-1/minicode/internal/uiconfig"
)

// keyBehavior 一条配置键被按下时要做的事(事件或缓冲操作)。
type keyBehavior func(*inputParser) *inputEvent

var actionBehaviors = map[string]keyBehavior{
	"help":    func(p *inputParser) *inputEvent { return &inputEvent{Kind: evHelp} },
	"mode":    func(p *inputParser) *inputEvent { return &inputEvent{Kind: evShiftTab} },
	"redraw":  func(p *inputParser) *inputEvent { return &inputEvent{Kind: evCtrlL} },
	"newline": func(p *inputParser) *inputEvent { return p.newline() },
	"undo":    func(p *inputParser) *inputEvent { return &inputEvent{Kind: evUndo} },
	"editor":  func(p *inputParser) *inputEvent { return &inputEvent{Kind: evEditor} },
	"search": func(p *inputParser) *inputEvent {
		if p.rich {
			return &inputEvent{Kind: evCtrlR}
		}
		return nil
	},
	"tool_view":      func(p *inputParser) *inputEvent { return &inputEvent{Kind: evCtrlO} },
	"todo":           func(p *inputParser) *inputEvent { return &inputEvent{Kind: evTodo} },
	"complete":       func(p *inputParser) *inputEvent { return &inputEvent{Kind: evTab} },
	"word_left":      func(p *inputParser) *inputEvent { return &inputEvent{Kind: evWordLeft} },
	"word_right":     func(p *inputParser) *inputEvent { return &inputEvent{Kind: evWordRight} },
	"word_delete":    func(p *inputParser) *inputEvent { return &inputEvent{Kind: evWordDelete} },
	"word_backspace": func(p *inputParser) *inputEvent { return &inputEvent{Kind: evWordBackspace} },
	"kill_word": func(p *inputParser) *inputEvent {
		if p.rich && p.buf.KillWord() {
			return &inputEvent{Kind: evChanged}
		}
		return nil
	},
	"kill_to_start": func(p *inputParser) *inputEvent {
		if p.rich && p.buf.KillToStart() {
			return &inputEvent{Kind: evChanged}
		}
		return nil
	},
	"kill_to_end": func(p *inputParser) *inputEvent {
		if p.rich && p.buf.KillToEnd() {
			return &inputEvent{Kind: evChanged}
		}
		return nil
	},
	"home": func(p *inputParser) *inputEvent {
		if p.rich && p.buf.MoveHome() {
			return &inputEvent{Kind: evMove}
		}
		return nil
	},
	"end": func(p *inputParser) *inputEvent {
		if p.rich && p.buf.MoveEnd() {
			return &inputEvent{Kind: evMove}
		}
		return nil
	},
	"page_up":   func(p *inputParser) *inputEvent { return &inputEvent{Kind: evPageUp} },
	"page_down": func(p *inputParser) *inputEvent { return &inputEvent{Kind: evPageDown} },
	"paste_image": func(p *inputParser) *inputEvent {
		if p.pasteImage != config.PasteImageOff {
			return p.pasteImageEvent("key") // Text=key:显式按键,失败要提示
		}
		return nil
	},
}

// keyLabelSwap 一条 [keys] 改动的显示替换(默认标签 → 配置后标签)。
// action 是改动所属的动作:keyLabelFor 按 action 精确取键名时不依赖
// from/to 的子串替换(#71 评审)。
type keyLabelSwap struct {
	action   string
	from, to string
}

// keyLabelSwaps 启动期(loadKeyActions)构建一次,渲染层此后只读——
// 面板/键位行每帧消费,不再每行读盘解析 toml(评审 #56 修复:原先
// displayKeyLabel 每次调用 LoadKeys→LoadLegacyUIConfig,contextKeyHint 每按键 × 每键
// 一次磁盘 IO)。loadKeyActions 在 src.run() 起 goroutine 之前调用,写入
// 先于一切并发读者(goroutine 创建即 happens-before)。
var keyLabelSwaps []keyLabelSwap

// loadKeyActions 从配置构造「规范键序列 → 行为」。启动期调用,非法配置已由
// uiconfig.LoadKeys 点名报错;这里只做 action → 行为 的查表。
func loadKeyActions() (map[string]keyBehavior, error) {
	keys, err := uiconfig.LoadKeys()
	if err != nil {
		return nil, err
	}
	out := make(map[string]keyBehavior, len(keys))
	for action, spec := range keys {
		if fn, ok := actionBehaviors[action]; ok {
			out[spec] = fn
		}
	}
	keyLabelSwaps = keyLabelSwaps[:0]
	for _, a := range keybind.Actions {
		if keys[a.Name] != a.Spec { // 改动过的键位:面板/键位行显示新键
			keyLabelSwaps = append(keyLabelSwaps, keyLabelSwap{action: a.Name, from: a.Label, to: keybind.Display(keys[a.Name])})
		}
	}
	return out, nil
}

// SetKeyActions 把 [keys] 解析出的键位行为装进 parser(启动期装配)。
func (p *inputParser) SetKeyActions(m map[string]keyBehavior) { p.keyActions = m }

// configured 返回该规范键序列对应的配置行为(未绑定返回 nil)。
func (p *inputParser) configured(spec string) *inputEvent {
	if spec == "" {
		return nil
	}
	if fn, ok := p.keyActions[spec]; ok {
		return fn(p)
	}
	return nil
}

// ctrlSpec 裸 Ctrl 字节 → 规范键序列。
func ctrlSpec(b byte) string {
	if b >= 1 && b <= 26 {
		return "ctrl+" + string(rune('a'+b-1))
	}
	if b == 0x1f {
		return "ctrl+/"
	}
	return ""
}

// altSpec Alt+码点 → 规范键序列。
func altSpec(code rune) string {
	if code == 0x7f || code == 0x08 {
		return "alt+backspace"
	}
	if code == 0x1f || code == '/' {
		return "alt+/"
	}
	return "alt+" + strings.ToLower(string(code))
}

// csiSpec CSI 序列的终字节 + 参数 → 规范键序列(方向/Home/End/PgUp/PgDn)。
func csiSpec(final byte, params string) string {
	if params != "" && final != '~' {
		return ""
	}
	switch final {
	case 'A':
		return "up"
	case 'B':
		return "down"
	case 'C':
		return "right"
	case 'D':
		return "left"
	case 'H':
		return "home"
	case 'F':
		return "end"
	case 'Z':
		return "shift+tab"
	case '~':
		switch params {
		case "1", "7":
			return "home"
		case "4", "8":
			return "end"
		case "3":
			return "delete"
		case "5":
			return "pageup"
		case "6":
			return "pagedown"
		}
	}
	return ""
}

// runeSpec 可打印 rune → 规范键序列(单一小写形态)。键序列语言全小写
// (Parse 规范化),'A' 与 'a' 同为 "a":裸字母绑定本就占掉打字键,不再
// 区分 shift(评审 nit:原先两分支同体,是死代码)。
func runeSpec(r rune) string {
	return strings.ToLower(string(r))
}

// displayKeyLabel 把键位表里的默认标签替换成用户配置的键(#56:面板/键位行
// 同源)。消费 keyLabelSwaps 快照——启动期已校验并构建,这里零 IO(评审修复:
// 原先每次渲染读盘解析 toml,contextKeyHint 每帧 × 每键触发)。
func displayKeyLabel(s string) string {
	for _, sw := range keyLabelSwaps {
		s = strings.ReplaceAll(s, sw.from, sw.to)
	}
	return s
}

// keyLabelFor 某个动作当前的键名标签(#71 输入框底边框键位提示用):该动作
// 被 [keys] 改过就取改后的键,否则取默认 Label;未知动作返回空串。
// 不复用 displayKeyLabel:它对整条标签做 ReplaceAll,complete 改绑后会把
// 「Shift+Tab」里的 Tab 也换掉。面板那条路径不在本票范围,保持原样。
func keyLabelFor(action string) string {
	for _, sw := range keyLabelSwaps {
		if sw.action == action {
			return sw.to
		}
	}
	for _, a := range keybind.Actions {
		if a.Name == action {
			return a.Label
		}
	}
	return ""
}
