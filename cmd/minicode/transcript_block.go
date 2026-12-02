// transcript_block.go — transcript 的逻辑块与折行(#34)。
//
// 滚动区里「一条输出」不再等于「一物理行」:块持有未截断原文,渲染时才按
// 显示宽度折成视觉行。这样长命令输出/CJK/emoji 在实时与 PageUp 回看里看到
// 的是同一份内容,改窗后重折也不丢字(幂等)。
//
// 折行按 uniseg 的 grapheme cluster 走:一个 emoji ZWJ 序列、一个组合字、
// 一个 CJK 宽字都整体搬动,绝不劈在两行中间;SGR 在续行开头重放、每行结尾
// 复位,残色不会泄到下一行。块按宽度缓存视觉行,重排是查表而非重算。
package main

import (
	"github.com/HeShen-1/minicode/internal/tui"
	"github.com/HeShen-1/minicode/internal/tui/toolcard"
	"strings"

	"github.com/rivo/uniseg"
)

// blockID 是逻辑块的稳定标识。工具行按 ID 原地改写,不再依赖绝对行号——
// 一旦上一行物理折行,绝对行号就会漂移,完成行会盖错位置(#34)。
type blockID int

// tblock 是一条逻辑输出:原文 + 最近一次宽度的视觉行缓存。
type tblock struct {
	id                blockID
	raw               string
	singleLine        bool                      // #103:命令标题按新宽缩为单行,查看器保留原文。
	cachedW           int                       // cacheRows 对应的宽度;0 = 无缓存
	cacheRows         []string                  // 视觉行(含每行结尾的 SGR 复位)
	toolBody          *toolBodyRow              // #98:全场查看器由标题挂载明细,跳过对话里的子块。
	explorationRows   []toolcard.ExplorationRow // 组的主界面替代画面，raw 仍属第一次调用。
	explorationHidden bool                      // 同组后续调用在账本仍有独立 ID。
	explorationTitle  string                    // 标题随 transcript 存活，不随明细一起淘汰。
}

func newBlock(id blockID, raw string) *tblock {
	return &tblock{id: id, raw: raw}
}

// setRaw 换原文并作废折行缓存;原文未变时零成本(重画帧不会无谓重算)。
func (b *tblock) setRaw(raw string) {
	if b.raw == raw {
		return
	}
	b.raw = raw
	b.cachedW, b.cacheRows = 0, nil
}

// rows 返回该块在 width 下的视觉行。空块也占一行(回看里的空行是分块间距)。
// 只保留最近一次宽度的缓存:反复拖窗不会按宽度无限累积。
func (b *tblock) rows(width int) []string {
	if b.explorationHidden {
		return nil
	}
	if b.toolBody != nil && b.toolBody.body != nil {
		// #102:按新宽度重算同一子块,仍只占一个物理行。
		return b.toolBody.body.rows(width)[b.toolBody.index : b.toolBody.index+1]
	}
	if b.cachedW == width && b.cacheRows != nil {
		return b.cacheRows
	}
	var r []string
	if b.explorationRows != nil {
		r = wrapExplorationRows(b.explorationRows, width)
	} else if b.singleLine {
		r = []string{fitCommandTitle(b.raw, width)}
	} else {
		r = wrapDisplay(b.raw, width)
	}
	b.cachedW, b.cacheRows = width, r
	return r
}

func (b *tblock) viewerRaw() string {
	if b.explorationTitle != "" {
		return b.explorationTitle
	}
	return b.raw
}

// wrapDisplay 把带 SGR 的原文折成视觉行,按显示宽度计、grapheme 不劈开。
// 每行结尾补 \x1b[0m;续行开头重放到目前为止的 SGR,保证颜色跨行延续。
// 去掉所有 SGR 后把各行拼接,逐字等于原文去 SGR 的结果(可还原性 #34)。
func wrapDisplay(s string, width int) []string {
	if width < 1 {
		width = 1
	}
	if s == "" {
		return []string{""}
	}
	var rows []string
	var cur strings.Builder
	var sgr strings.Builder // 已生效的 SGR,续行重放
	cells := 0
	flush := func() {
		rows = append(rows, cur.String()+"\x1b[0m")
		cur.Reset()
		cells = 0
	}
	for _, tok := range ansiTokens(s) {
		if strings.HasPrefix(tok, "\x1b") {
			cur.WriteString(tok)
			if isSGR(tok) {
				if tok == "\x1b[m" || tok == "\x1b[0m" {
					sgr.Reset() // 复位:之后的续行不再继承旧色
				} else {
					sgr.WriteString(tok)
				}
			}
			continue
		}
		g := uniseg.NewGraphemes(tok)
		for g.Next() {
			cluster := g.Str()
			w := uniseg.StringWidth(cluster)
			if w < 1 {
				w = 1 // 零宽群集也占一格,防止无限折行
			}
			if cells > 0 && cells+w > width {
				flush()
				cur.WriteString(sgr.String()) // 换行后恢复颜色
			}
			cur.WriteString(cluster)
			cells += w
		}
	}
	flush()
	return rows
}

// ansiTokens 把串切成「完整 ESC 序列」与「非 ESC 文本段」两类 token。
// 先把转义序列摘出来再喂 grapheme,避免 uniseg 把 CSI 的数字/分号当成字。
func ansiTokens(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			i++
			continue
		}
		if i > start {
			out = append(out, s[start:i])
		}
		j := i + 1
		if j < len(s) {
			switch s[j] {
			case '[': // CSI:参数/中间字节 0x20-0x3f,终结字节 0x40-0x7e
				j++
				for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
					j++
				}
				if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
					j++
				}
			case ']': // OSC:到 BEL 或 ST(ESC \) 为止
				j++
				for j < len(s) {
					if s[j] == 0x07 {
						j++
						break
					}
					if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
			default: // ESC + 单字节(如 ESC c)
				j++
			}
		}
		if j > len(s) {
			j = len(s)
		}
		out = append(out, s[i:j])
		i = j
		start = i
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// isSGR 判断一个 ESC 序列是不是 SGR(CSI … m)。只有 SGR 需要跨行重放;
// 光标移动一类序列不继承,否则续行会跳位。
func isSGR(tok string) bool {
	return len(tok) >= 3 && tok[0] == 0x1b && tok[1] == '[' && tok[len(tok)-1] == 'm'
}

// 保留标题末端的状态、耗时和箭头。只在标题放不下时裁剪中间。
func fitCommandTitle(raw string, width int) string {
	if strings.ContainsAny(raw, "\r\n\t") {
		raw = strings.NewReplacer("\n", " ", "\r", " ", "\t", "    ").Replace(raw)
	}
	limit := max(1, width-1)
	if tui.TerminalWidth(raw) <= limit {
		return raw + "\x1b[0m"
	}
	text := tui.Strip(raw)
	clusters := uniseg.NewGraphemes(text)
	var prefix string
	left := (limit - 1) / 2
	cells := 0
	for clusters.Next() {
		g := clusters.Str()
		w := tui.TerminalWidth(g)
		cells += w
		if w > left {
			left = -1
			continue
		}
		left -= w
		_, end := clusters.Positions()
		prefix = text[:end]
	}
	// 滑动后缀窗口,让宽字符和组合簇都保持完整。
	room := limit - 1 - tui.TerminalWidth(prefix)
	start := len(text)
	clusters.Reset()
	for clusters.Next() {
		cells -= tui.TerminalWidth(clusters.Str())
		if cells <= room {
			_, start = clusters.Positions()
			break
		}
	}
	return prefix + "…" + text[start:] + "\x1b[0m"
}
