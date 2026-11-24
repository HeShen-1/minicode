// terminput_paste_image.go — parser 侧的图片粘贴状态(terminput.go 已过 800 行,
// 按 terminput_search 等的拆法独立成文件)。
//
// parser 仍是纯状态机:这里只造事件、改缓冲;读系统剪贴板(起子进程)在
// dispatch 侧 handlePasteImage 调 PasteImage 时发生,pasteImageFn 是测试缝。
package main

import (
	"net/url"
	"strings"

	"github.com/HeShen-1/minicode/internal/config"
)

// startPaste 进入粘贴态;标记后面的内容走 stepPaste。
// 图片粘贴(终端只传文本,图片得去系统剪贴板拿):auto 档在每次粘贴开始时
// 先出一个 evPasteImage,dispatch 去读剪贴板——有图就把 @路径 插进缓冲,
// 没图就什么也不做,随后的文本粘贴照常。探测放在 dispatch 而不是这里:
// 读剪贴板要起子进程,parser 必须是纯状态机、不碰 IO。
func (p *inputParser) startPaste() *inputEvent {
	p.inPaste = true
	if p.pasteImage == config.PasteImageAuto {
		return p.pasteImageEvent("")
	}
	return nil
}

// pasteImageEvent 造 evPasteImage。Text="key" 表示显式按键(失败要提示)。
// 解析整批在前、派发在后:终端一次 read 送达 "\x16\r" 或粘贴标记后紧跟换行时,
// 本事件与 Enter 同批——enter() 见 pasteImagePending>0 就不取走缓冲(held 行),
// 派发到这里才把 @ 引用插进缓冲,evLine 随后经 takeLine 取最终文本。
func (p *inputParser) pasteImageEvent(text string) *inputEvent {
	p.pasteImagePending++
	return &inputEvent{Kind: evPasteImage, Text: text}
}

// pasteImageDispatched 图片事件已派发;held 行可在最后一个图片事件后定型。
func (p *inputParser) pasteImageDispatched() {
	if p.pasteImagePending > 0 {
		p.pasteImagePending--
	}
}

// takeLine 取 held 提交行的最终文本(含派发期插入的 @ 引用)并清缓冲。
func (p *inputParser) takeLine() (text, display string) {
	text = p.buf.Text()
	display, _ = p.buf.View()
	p.buf.Clear()
	p.lineHeld = false
	return text, display
}

// SetPasteImage 注入 [ui].paste_image 档位(off|key|auto)。
func (p *inputParser) SetPasteImage(mode string) { p.pasteImage = mode }

// PasteImage 读剪贴板落临时文件,把 @绝对路径 插到光标处(前面补空格隔开
// 已有文字);返回展示文案(false = 剪贴板没图/不可用,不提示)。
//
// srcPath 非空 = 图来自「复制的图片文件」:终端会把同一段路径当文本粘进来
// (实机反馈:输入框里同时出现 @/tmp/… 与 /home/…/粘贴的图像 (14).png),
// 而「整块先解析、后派发」意味着那段文本此刻已在缓冲里、紧贴光标前。
// 这里把它删掉,只留 @ 引用——带空格的原路径会被当成普通文本,模型读不到图。
func (p *inputParser) PasteImage() (string, bool) {
	fn := p.pasteImageFn
	if fn == nil {
		fn = pasteImage
	}
	path, _, srcPath, err := fn()
	if err != nil {
		return "", false
	}
	if srcPath != "" {
		p.dropTextBeforeCursor(pastePathForms(srcPath))
	}
	ref := "@" + path
	if p.buf.Len() > 0 && !strings.HasSuffix(p.buf.Text(), " ") {
		ref = " " + ref
	}
	p.buf.Insert(ref)
	return ref, true
}

// pastePathForms 同一路径在粘贴文本里的各种形态:裸路径与 file:// URI
// (终端按剪贴板 text/uri-list 原样给出,未百分号解码)。
func pastePathForms(path string) []string {
	uri := "file://" + (&url.URL{Path: path}).EscapedPath()
	if uri == "file://"+path {
		return []string{path}
	}
	return []string{path, uri}
}

// dropTextBeforeCursor 若光标前紧邻 text(任一形态)则删掉;否则不动。
// 只认紧邻:路径前面是否补过空格由终端决定,这里不多猜。
func (p *inputParser) dropTextBeforeCursor(forms []string) {
	for _, s := range forms {
		n := len([]rune(s))
		if n == 0 || n > p.buf.cur {
			continue
		}
		if string(p.buf.runes[p.buf.cur-n:p.buf.cur]) != s {
			continue
		}
		p.buf.snapshot()
		p.buf.runes = append(p.buf.runes[:p.buf.cur-n], p.buf.runes[p.buf.cur:]...)
		p.buf.cur -= n
		return
	}
}
