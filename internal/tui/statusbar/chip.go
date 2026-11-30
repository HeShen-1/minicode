package statusbar

import (
	"fmt"
	"strconv"

	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// renderChip 徽章唯一出口(#77):状态徽章(chipSeg)与档位药丸共用。
// TTY:药丸形态,块内左右各 1 格空白,与文字同段 SGR;主题未设 chip_bg 时加反色
// (块 = 段色、字 = 终端背景)。非 TTY:不加内边距、不加反色,只套 ChipStyle
// (chip_bg 非空才带底色),沿用 ctxBarStyled 的 TTY 约定保住管道字节。
func renderChip(t theme.Theme, tty bool, fg, text string) string {
	st := theme.ChipStyle(fg, t.ChipBg)
	if !tty {
		return st.Render(text)
	}
	if t.ChipBg == "" {
		st = st.Reverse(true)
	}
	return st.Render(" " + text + " ")
}

// chipSeg 光谱徽章(#33):StatusChips 命中的段整段重排为无色文本再上徽章
// 样式;未命中的段走原 seg(plain 契约逐字节不动)。
func chipSeg(t theme.Theme, tty bool, tick int, name string, s State, fallback func(string) string) string {
	fg, ok := t.StatusChips[name]
	if !ok {
		return fallback(name)
	}
	raw := rawSeg(name, s, tick)
	// #79:档位药丸按档位着色(work=Ok plan=Warn yolo=Err),StatusChips["mode"]
	// 只是未知档位的退路;default 档不画药丸,走原 val(m) 文本分支(与
	// status_mode_pill 的规则一致)。只在 TTY 生效,非 TTY 字节不动。
	if name == "mode" && tty {
		if string(s.Mode) == "default" {
			return fallback(name)
		}
		if c := t.ModeColor(string(s.Mode)); c != "" {
			fg = c
		}
	}
	if raw == "" {
		return ""
	}
	return renderChip(t, tty, fg, raw)
}

// rawSeg 徽章段的纯文本(无 SGR;tokens 段在窗口已知时带矩形进度条,不上色)。
func rawSeg(name string, s State, tick int) string {
	switch name {
	case "host":
		if s.User == "" || s.Host == "" {
			return ""
		}
		return s.User + "@" + s.Host
	case "cwd":
		return s.Cwd
	case "git":
		if s.GitBranch == "" {
			return ""
		}
		return "git " + s.GitBranch
	case "model":
		return s.Model
	case "profile":
		return s.Profile
	case "ctx":
		if s.CtxWindow > 0 {
			pct := ctxPercent(s)
			return fmt.Sprintf("ctx %d%% %s", pct, ctxBars(pct))
		}
		return "ctx " + kfmt(s.CtxUsed)
	case "effort":
		return tui.Strip(renderEffortSeg(s.Effort, tick))
	case "mode":
		return string(s.Mode)
	case "tokens":
		base := "in " + strconv.Itoa(s.TokensIn) + " out " + strconv.Itoa(s.TokensOut)
		if s.CtxWindow > 0 {
			pct := ctxPercent(s) // 条与 ctx 段同源,不拿会话累计冒充当前占用
			base += " " + ctxBars(pct) + " " + strconv.Itoa(pct) + "%"
		}
		return base
	default:
		return "turn " + TurnValue(s.Turn, s.MaxTurns)
	}
}

// TurnValue 轮次值的文本(状态行徽章与查看器状态页共用,只此一份定义)。
func TurnValue(turn, max int) string {
	value := strconv.Itoa(turn)
	if max > 0 {
		value += "/" + strconv.Itoa(max)
	}
	return value
}

// kfmt 紧凑计数(#33 状态行六段都要可见):1234 → 1.2k。
func kfmt(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	f := float64(n) / 1000
	if f < 10 {
		return fmt.Sprintf("%.1fk", f)
	}
	return fmt.Sprintf("%dk", int(f))
}
