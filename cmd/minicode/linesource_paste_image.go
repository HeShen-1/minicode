// linesource_paste_image.go — 粘贴图片的 dispatch 侧(linesource.go 已过 800 行,
// 按 box_state / linesource_perm 的拆法独立成文件)。
//
// 两条到达路径同一个事件:
//   - auto 档:每次 bracketed paste 开始,startPaste 先出 evPasteImage 再收文本;
//     有图就插 @路径,没图静默,随后的文本粘贴照常(终端 paste 与剪贴板
//     读的是同一份内容,图片走剪贴板、文本走 stdin,各走各的不冲突);
//   - 显式 Ctrl-V(paste_image 键):剪贴板没图时提示一行,别让用户以为键坏了。
//
// 读剪贴板起子进程(有超时),在读循环 goroutine 里同步跑:这段时间不读键,
// 1.5s 上限可接受——换异步会让 @ 引用落在后续粘贴文本之后,顺序反了。
package main

import (
	"fmt"
)

// handlePasteImage 处理 evPasteImage:explicit=true 表示用户按键触发(失败要提示)。
func (s *lineSource) handlePasteImage(e inputEvent) {
	s.mu.Lock()
	s.parser.pasteImageDispatched()
	ref, ok := s.parser.PasteImage()
	s.mu.Unlock()
	if !ok {
		if e.Text == "key" && s.box != nil && s.box.IsActive() {
			fmt.Fprint(s.out, "\x1b[?25l") // 提示不抢光标
			fmt.Fprintln(s.out, pasteImageHint("剪贴板里没有图片(或系统无剪贴板工具)"))
		}
		return
	}
	// 与 evEcho 同一条回显路:框在场整框重画,否则逐字回显。
	if s.box != nil && s.box.IsActive() {
		s.mu.Lock()
		buf, cur := s.parser.View()
		s.mu.Unlock()
		s.box.Live(buf, cur)
		s.box.Redraw(buf, cur)
	} else {
		fmt.Fprint(s.out, ref)
	}
}

// pasteImageHint 提示文案(explicit 失败时一行;非 TTY 路径不经这里)。
func pasteImageHint(msg string) string { return msg + "\n" }
