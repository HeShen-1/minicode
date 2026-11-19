// transcript.go — 固定布局下跟踪输出位置,并保留全部输出行供 PageUp/PageDown 回看。
// ANSI 滚动区自己处理溢出滚动,我们只在内容少时把下一段输出放在 header 下方;
// 所有 TTY 输出经 trans.writer() 写出,按 \n 推进 row 并存行,越界后夹在区底。
package main

import (
	"fmt"
	"io"
	"strings"
	"sync"
)

type transcript struct {
	mu          sync.Mutex // agent 写行 / 读循环展开工具行 / 回看重画共用
	out         io.Writer
	top, bottom int
	row         int      // 下一段输出的绝对行号(1 基)
	lines       []string // 全部输出行(含 SGR),供回看
	open        bool     // 末行尚未收到 \n(下一段要接在它后面)
	offset      int      // 0 = 实时(看最新);>0 = 向上回看的行数
}

func newTranscript(out io.Writer, top, bottom int) *transcript {
	return &transcript{out: out, top: top, bottom: bottom, row: top}
}

// writer 包一层:记录写入的行,推进当前行。
func (t *transcript) writer() io.Writer { return transWriter{t} }

type transWriter struct{ t *transcript }

func (w transWriter) Write(p []byte) (int, error) {
	w.t.mu.Lock()
	defer w.t.mu.Unlock()
	written, err := w.t.out.Write(p)
	if written > 0 {
		w.t.recordLocked(string(p[:written]))
	}
	return written, err
}

// recordLocked 把一块输出拆行存起来,并按换行数推进 row。调用方持锁。
func (t *transcript) recordLocked(s string) {
	endsNL := strings.HasSuffix(s, "\n")
	parts := strings.Split(s, "\n")
	if endsNL {
		parts = parts[:len(parts)-1] // 末尾 \n 的空段不是新行
	}
	for i, part := range parts {
		if i == 0 && t.open && len(t.lines) > 0 {
			t.lines[len(t.lines)-1] += part // 接到未换行的末行
		} else {
			t.lines = append(t.lines, part)
		}
	}
	t.open = !endsNL && len(s) > 0
	t.row = t.top + len(t.lines)
	if t.open {
		t.row-- // 光标还在未换行的末行上
	}
	if t.row > t.bottom {
		t.row = t.bottom
	}
}

// writeLines 把整行写进 transcript(横幅/回显用),等价于 Fprintln 到 writer。
func (t *transcript) writeLines(lines []string) {
	for _, l := range lines {
		fmt.Fprintln(t.writer(), l)
	}
}

// gap 在 transcript 末尾补一个空行(回合分块间距);末行已经空了就不重复补。
// 只给富主题的回合排版用,plain/line-mode 不调用,历史字节不变。
func (t *transcript) gap() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.lines) == 0 || strings.TrimSpace(ansiStrip(t.lines[len(t.lines)-1])) == "" {
		return
	}
	fmt.Fprint(t.out, "\n")
	t.recordLocked("\n")
}

// addLine 追加一整行并返回它在 lines 里的下标(v3 工具实时行:先落后改)。
// width > 0 时按可见宽度截断,保证「一行 = 一物理行」——否则运行行折行
// 后,完成时的原地改写只清得掉第一行。
func (t *transcript) addLine(s string, width int) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open { // 末行是半截输出:先换行,别把工具行粘上去(否则 setLine 会吃掉正文)
		fmt.Fprint(t.out, "\n")
		t.open = false
		t.row++
		if t.row > t.bottom {
			t.row = t.bottom
		}
	}
	if width > 0 {
		s = fitHeadANSI(s, width)
	}
	fmt.Fprintln(t.out, s)
	t.recordLocked(s + "\n")
	if len(t.lines) == 0 {
		return 0
	}
	return len(t.lines) - 1
}

// setLine 改一行存量文本;屏上可见时同时重画该行,不可见就等回看。
// 光标最终回到下一段输出的起点,不打断 agent 的连续输出。
func (t *transcript) setLine(idx int, s string, width int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if idx < 0 || idx >= len(t.lines) {
		return
	}
	t.lines[idx] = s
	start, end := t.viewRangeLocked()
	if idx < start || idx >= end || t.offset > 0 {
		return
	}
	fmt.Fprint(t.out, at(t.top+idx-start, 1)+"\x1b[2K"+fitHeadANSI(s, width))
	fmt.Fprint(t.out, at(t.row, 1))
}

// viewRangeLocked 当前滚动区窗口在 lines 中的 [start,end)。调用方持锁。
func (t *transcript) viewRangeLocked() (int, int) {
	n := t.visible()
	end := len(t.lines) - t.offset
	if end > len(t.lines) {
		end = len(t.lines)
	}
	if end < 0 {
		end = 0
	}
	start := end - n
	if start < 0 {
		start = 0
		end = start + n
		if end > len(t.lines) {
			end = len(t.lines)
		}
	}
	return start, end
}

// insertLines 在 at 处插入若干行(工具展开)。
func (t *transcript) insertLines(at int, lines []string) {
	if len(lines) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if at < 0 {
		at = 0
	}
	if at > len(t.lines) {
		at = len(t.lines)
	}
	out := make([]string, 0, len(t.lines)+len(lines))
	out = append(out, t.lines[:at]...)
	out = append(out, lines...)
	out = append(out, t.lines[at:]...)
	t.lines = out
	t.row += len(lines)
	if t.row > t.bottom {
		t.row = t.bottom
	}
}

// removeLines 删掉 [at, at+n)(工具收起)。
func (t *transcript) removeLines(at, n int) {
	if at < 0 || n <= 0 || at >= len(t.lines) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if at+n > len(t.lines) {
		n = len(t.lines) - at
	}
	t.lines = append(t.lines[:at], t.lines[at+n:]...)
	t.row -= n
	if t.row < t.top {
		t.row = t.top
	}
}

// repaint 把当前视图整块重画到滚动区(展开/收起后行号会移动)。
func (t *transcript) repaint(width int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var sb strings.Builder
	for i, r := range t.viewLocked(width) {
		sb.WriteString(clearRow(t.top + i))
		sb.WriteString(r)
	}
	sb.WriteString(at(t.row, 1))
	fmt.Fprint(t.out, sb.String())
}

func (t *transcript) advance(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.row += n
	if t.row > t.bottom {
		t.row = t.bottom
	}
}

// seek 把光标移到下一段输出的起点。
func (t *transcript) seek() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return at(t.row, 1)
}

// reset 重置到区顶(/new 清屏后)。
func (t *transcript) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.row, t.lines, t.open, t.offset = t.top, nil, false, 0
}

// visible 滚动区可见行数。
func (t *transcript) visible() int { return t.bottom - t.top + 1 }

// scrollBy 向上(delta<0)/向下(delta>0)翻页,夹在 [0, 可回看上限]。
func (t *transcript) scrollBy(delta int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	max := len(t.lines) - t.visible()
	if max < 0 {
		max = 0
	}
	t.offset += -delta * (t.visible() - 1) // 上翻一屏 = offset 增加
	if t.offset < 0 {
		t.offset = 0
	}
	if t.offset > max {
		t.offset = max
	}
}

// live 回到底部(一打字就调用)。
func (t *transcript) live() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.offset = 0
}

// view 当前应显示在滚动区的行(不足补空)。
func (t *transcript) view(width int) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.viewLocked(width)
}

func (t *transcript) viewLocked(width int) []string {
	n := t.visible()
	start, end := t.viewRangeLocked()
	rows := make([]string, 0, n)
	for i := start; i < end; i++ {
		rows = append(rows, fitHeadANSI(t.lines[i], width))
	}
	for len(rows) < n {
		rows = append(rows, "")
	}
	return rows
}
