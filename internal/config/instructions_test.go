package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/permission"
)

func TestInstructionDiscoveryOrder(t *testing.T) {
	dir := writeToml(t, "")
	for _, name := range instructionFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("指令来自 "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text, src, trunc, err := LoadInstructions(dir)
	if err != nil || src != "AGENTS.md" || trunc || !strings.Contains(text, "指令来自 AGENTS.md") {
		t.Fatalf("首个命中应是 AGENTS.md: text=%q src=%q trunc=%v err=%v", text, src, trunc, err)
	}
	os.Remove(filepath.Join(dir, "AGENTS.md"))
	_, src, _, _ = LoadInstructions(dir)
	if src != "CLAUDE.md" {
		t.Fatalf("AGENTS.md 不在时应用 CLAUDE.md, got %q", src)
	}
	os.Remove(filepath.Join(dir, "CLAUDE.md"))
	_, src, _, _ = LoadInstructions(dir)
	if src != "MINICODE.md" {
		t.Fatalf("前两个不在时应用 MINICODE.md, got %q", src)
	}
	os.Remove(filepath.Join(dir, "MINICODE.md"))
	text, src, _, err = LoadInstructions(dir)
	if err != nil || text != "" || src != "" {
		t.Fatalf("都没有时应静默不注入: text=%q src=%q err=%v", text, src, err)
	}
}

func TestInstructionBudgetTruncatesWithHeadAndNote(t *testing.T) {
	dir := writeToml(t, "[agent]\ninstructions_budget = 120\n")
	long := strings.Repeat("项目约定", 40) // 160 字符 > 120
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(long), 0o644); err != nil {
		t.Fatal(err)
	}
	text, src, trunc, err := LoadInstructions(dir)
	if err != nil || src != "AGENTS.md" || !trunc {
		t.Fatalf("want truncated, got src=%q trunc=%v err=%v", src, trunc, err)
	}
	if !strings.HasPrefix(text, "项目约定") {
		t.Fatalf("应保头: %q", text[:min(40, len(text))])
	}
	if !strings.Contains(text, "已截断") {
		t.Fatalf("截断需带标注行: %q", text)
	}
}

func TestInstructionBudgetInvalidNamedError(t *testing.T) {
	dir := writeToml(t, "[agent]\ninstructions_budget = 99\n")
	os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("hi"), 0o644)
	if _, _, _, err := LoadInstructions(dir); err == nil || !strings.Contains(err.Error(), "instructions_budget") {
		t.Fatalf("非法预算应点名报错, got %v", err)
	}
}

func TestProjectInstructionsToggleAndPromptInjection(t *testing.T) {
	dir := writeToml(t, "")
	os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("这是项目专属指令。"), 0o644)
	prompt := SystemPromptFor("default", permission.ModeDefault)
	if !strings.Contains(prompt, "## 项目指令(来源: AGENTS.md)") || !strings.Contains(prompt, "这是项目专属指令。") {
		t.Fatalf("system prompt 应带注入段:\n%s", prompt)
	}

	off := writeToml(t, "[agent]\nproject_instructions = false\n")
	os.WriteFile(filepath.Join(off, "AGENTS.md"), []byte("不该出现"), 0o644)
	prompt = SystemPromptFor("default", permission.ModeDefault)
	if strings.Contains(prompt, "不该出现") || strings.Contains(prompt, "项目指令(来源") {
		t.Fatalf("开关关闭时不注入:\n%s", prompt)
	}
}

func TestSubagentBaselineHasNoProjectInstructions(t *testing.T) {
	// #22:子代理 prompt 即全部背景,不能被继承项目指令。
	// 注入只发生在 SystemPromptFor,裸 SystemPrompt(eval/子代理基线)不注入。
	dir := writeToml(t, "")
	os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("专属指令不应进裸 prompt"), 0o644)
	if strings.Contains(SystemPrompt("default"), "专属指令不应进裸 prompt") {
		t.Fatal("裸 SystemPrompt 不应注入项目指令")
	}
}
