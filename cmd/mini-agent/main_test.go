package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/mini-agent/internal/sessions"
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

// sessions 子命令的输出契约:一行 = 时间 + id + 首问,新 → 旧;
// 空项目给一句指引而不是空屏。
func TestListSessionsOutput(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("MINI_AGENT_DIR", filepath.Join(root, "proj"))

	cwd := filepath.Join(root, "proj")
	dir := filepath.Join(root, ".mini-agent", "sessions", sessions.ProjectSlug(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := `{"type":"session_meta","ts":"2026-11-16T15:30:00+08:00","cwd":"%[1]s","started_at":"2026-11-16T15:30:00+08:00","profile":"default","model":"glm-5.3-flash"}` + "\n"
	msg := `{"type":"message","ts":"2026-11-16T15:30:01+08:00","message":{"role":"user","blocks":[{"type":"text","text":"冒烟测试首问"}]}}` + "\n"
	ans := `{"type":"message","ts":"2026-11-16T15:30:05+08:00","message":{"role":"assistant","blocks":[{"type":"text","text":"好的"}]}}` + "\n"
	body := fmt.Sprintf(meta, cwd) + msg + ans
	if err := os.WriteFile(filepath.Join(dir, "20261116-153000_smoke.jsonl"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := listSessions(&out); err != nil {
		t.Fatalf("listSessions: %v", err)
	}
	line := out.String()
	for _, want := range []string{"2026-11-16 15:30:00", "20261116-153000_smoke", "冒烟测试首问"} {
		if !strings.Contains(line, want) {
			t.Fatalf("sessions output missing %q:\n%s", want, line)
		}
	}
}

// 空项目:给指引,不出错、不空屏。
func TestListSessionsEmptyProject(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MINI_AGENT_DIR", filepath.Join(t.TempDir(), "proj"))

	var out bytes.Buffer
	if err := listSessions(&out); err != nil {
		t.Fatalf("listSessions: %v", err)
	}
	if !strings.Contains(out.String(), "还没有历史会话") {
		t.Fatalf("empty project must print guidance, got %q", out.String())
	}
}

// 提示行单一事实来源(Review #12/#13):空缓冲时与历史提示逐字节一致
// (非交互/评测路径零变化);有预打内容时重绘必须带出缓冲,不再"看不见
// 但还在缓冲里"。
func TestReplPromptRedrawsBuffer(t *testing.T) {
	if got := replPrompt(&lineSource{parser: newInputParser()}); got != "\n你> " {
		t.Fatalf("空缓冲提示行必须逐字节等于历史形态, got %q", got)
	}
	ls := &lineSource{parser: newInputParser()}
	ls.parser.feed([]byte("预打的字"))
	if got := replPrompt(ls); got != "\n你> 预打的字" {
		t.Fatalf("重绘应带出编辑缓冲, got %q", got)
	}
}
