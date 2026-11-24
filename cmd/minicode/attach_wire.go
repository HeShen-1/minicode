// attach_wire.go — #64 图片附件在 cmd 层的装配:[attachments] 配置 →
// read_file 的 ImageReader 与 @ 引用的图片加载器。两者共用同一份 attach.Config,
// 保证「工具读图」与「@ 引用图」看到的是同一套缩放/格式规则。
package main

import (
	"fmt"

	"github.com/HeShen-1/minicode/internal/attach"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/tools"
)

// toAttachConfig 把 [attachments] 配置翻译成 attach.Config(两包不通婚:
// config 不 import attach,attach 不 import config,cmd 层做桥)。
func toAttachConfig(c config.AttachmentsSpec) attach.Config {
	return attach.Config{
		Enabled:     c.Enabled,
		MaxBytes:    c.MaxBytes,
		MaxEdge:     c.MaxEdge,
		JPEGQuality: c.JPEGQuality,
		AutoResize:  c.AutoResize,
		SVGToPNG:    c.SVGToPNG,
		Formats:     c.Formats,
	}
}

// placeholder 文案:模型可见、会话流可读、不依赖协议。尺寸未知时省略 WxH。
func placeholder(name string, img *llm.ImageData) string {
	if img != nil && img.Width > 0 {
		return fmt.Sprintf("[image: %s %dx%d]", name, img.Width, img.Height)
	}
	return fmt.Sprintf("[image: %s]", name)
}

// makeImageReader 造 read_file 用的 ImageReader。enabled=false 时返回 nil
// (read_file 把图片当文本读,行为与 #64 之前一致——这是用户显式要的)。
// 格式不在白名单 / 加载失败:img=nil,text 说明原因,不算工具错误。
func makeImageReader(cfg config.AttachmentsSpec) tools.ImageReader {
	if !cfg.Enabled {
		return nil
	}
	ac := toAttachConfig(cfg)
	return func(abs, rel string) (string, *llm.ImageData) {
		if !ac.Allowed(rel) {
			return fmt.Sprintf("[image: %s 格式不在 attachments.formats 白名单内]", rel), nil
		}
		res := attach.Load(abs, rel, ac)
		if res.Image == nil {
			return res.Placeholder, nil
		}
		return placeholder(rel, res.Image), res.Image
	}
}

// atImageLoader 造 @ 引用用的图片加载器(与 makeImageReader 同一套规则);
// enabled=false 时返回 nil(expandAtMessageCfg 按文本读)。
func atImageLoader(cfg config.AttachmentsSpec) func(abs, rel string) (string, *llm.ImageData) {
	r := makeImageReader(cfg)
	if r == nil {
		return nil
	}
	return func(abs, rel string) (string, *llm.ImageData) { return r(abs, rel) }
}
