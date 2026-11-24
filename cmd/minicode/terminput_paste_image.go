// terminput_paste_image.go — parser 侧的图片粘贴状态(terminput.go 已过 800 行,
// 按 terminput_search 等的拆法独立成文件)。
//
// parser 仍是纯状态机:这里只造事件、改缓冲;读系统剪贴板(起子进程)在
// dispatch 侧 handlePasteImage 调 PasteImage 时发生,pasteImageFn 是测试缝。
package main

import (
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
func (p *inputParser) PasteImage() (string, bool) {
	fn := p.pasteImageFn
	if fn == nil {
		fn = pasteImage
	}
	path, _, err := fn()
	if err != nil {
		return "", false
	}
	ref := "@" + path
	if p.buf.Len() > 0 && !strings.HasSuffix(p.buf.Text(), " ") {
		ref = " " + ref
	}
	p.buf.Insert(ref)
	return ref, true
}
