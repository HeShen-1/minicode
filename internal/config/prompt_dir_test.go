package config

import (
	"strings"
	"testing"
)

func TestSystemPromptAtUsesExplicitDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	if got, want := SystemPromptAt("default", dir), SystemPrompt("default"); got != want {
		t.Fatal("显式目录的提示词应与默认路径一致")
	}
	other := t.TempDir()
	prompt := SystemPromptAt("default", other)
	if !strings.Contains(prompt, "工作目录: "+other+"(") || strings.Contains(prompt, "工作目录: "+dir+"(") {
		t.Fatal("提示词未使用指定的工作目录")
	}
}
