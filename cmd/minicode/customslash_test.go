package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
	"github.com/HeShen-1/minicode/internal/tui/statusbar"
)

func TestCustomSlashCommandsLoadMenuAndExpand(t *testing.T) {
	base := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", base)
	t.Cleanup(clearCustomCommands)
	dir := filepath.Join(base, ".minicode", "commands")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fix.md"), []byte("# 修测试\n跑测试并修:{{arg}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := reloadCustomCommands(base); err != nil {
		t.Fatal(err)
	}

	found := false
	for _, c := range slashCommandList() {
		if c.Name == "/fix" && strings.Contains(c.Desc, "[项目]") {
			found = true
		}
	}
	if !found {
		t.Fatalf("菜单表应含项目命令并标注来源: %+v", slashCommandList())
	}
	if _, ok := completeSlash("/fi"); !ok {
		t.Fatal("Tab 补全应识别项目命令")
	}
	prompt, ok := customCommandPrompt("/fix internal/config 失败")
	if !ok || !strings.Contains(prompt, "跑测试并修:internal/config 失败") {
		t.Fatalf("参数拼接错误: ok=%v prompt=%q", ok, prompt)
	}

	// runSlash 把展开后的提示词交给 REPL(不自己执行、不发给模型)。
	var out bytes.Buffer
	msgs := []llm.Message{}
	st := &slashState{
		messages: &msgs, reads: tools.NewReadTracker(), quit: new(bool),
		status: &statusbar.State{Mode: permission.ModeDefault, MaxTurns: 20}, out: &out,
	}
	if !runSlash("/fix 修掉 panic", st) || st.pendingPrompt == "" {
		t.Fatalf("/fix 应本地消化并设置待发送提示词: %q", out.String())
	}
	if !strings.Contains(st.pendingPrompt, "跑测试并修:修掉 panic") {
		t.Fatalf("展开结果: %q", st.pendingPrompt)
	}
}

func TestCustomSlashConflictReported(t *testing.T) {
	base := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", base)
	t.Cleanup(clearCustomCommands)
	dir := filepath.Join(base, ".minicode", "commands")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "undo.md"), []byte("# 撞车\n正文"), 0o644)
	if err := reloadCustomCommands(base); err == nil || !strings.Contains(err.Error(), "冲突") {
		t.Fatalf("与内置命令冲突应点名报错, got %v", err)
	}
}
