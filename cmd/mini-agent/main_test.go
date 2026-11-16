package main

import (
	"bytes"
	"strings"
	"testing"
)

// 打字机:TextDelta 原文直通(边到边出,不做缓冲/合并)。
func TestStreamPrinterTextDelta(t *testing.T) {
	var buf bytes.Buffer
	p := &streamPrinter{w: &buf}
	p.TextDelta("你好")
	p.TextDelta("世界")
	if buf.String() != "你好世界" {
		t.Fatalf("正文增量必须原文直通, got %q", buf.String())
	}
	if !p.wroteText {
		t.Fatal("流出正文后 wroteText 必须置位")
	}
}

// thinking 占位:一段思考只渲染一次暗色占位行,内容永不展开;正文到来复位,
// 再来一段思考再渲染一次(每段各占一行,留位不展开,#11)。
func TestStreamPrinterThinkingPlaceholder(t *testing.T) {
	var buf bytes.Buffer
	p := &streamPrinter{w: &buf}
	p.ThinkingDelta("内心活动内容一")
	p.ThinkingDelta("内心活动内容二")
	out := buf.String()
	if strings.Count(out, "(thinking…)") != 1 {
		t.Fatalf("一段思考只渲染一次占位, got %q", out)
	}
	if strings.Contains(out, "内心活动") {
		t.Fatal("thinking 内容不得展开")
	}
	if !strings.Contains(out, "\x1b[2m") {
		t.Fatalf("占位必须是暗色(ANSI dim), got %q", out)
	}

	// 正文到来复位;下一段思考重新占位
	p.TextDelta("正文")
	p.ThinkingDelta("又想")
	if strings.Count(buf.String(), "(thinking…)") != 2 {
		t.Fatalf("每段思考各占一行, got %q", buf.String())
	}
}
