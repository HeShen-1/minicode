package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCommand(t *testing.T, base, name, body string) {
	t.Helper()
	dir := filepath.Join(base, CustomCommandsDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadCustomCommandsAndExpand(t *testing.T) {
	base := writeToml(t, "")
	writeCommand(t, base, "test.md", "# 跑测试并修失败\n请跑 `go test ./...`,有失败就定位并修复。\n\n用户补充:{{arg}}\n选中:{{selection}}\n")
	cmds, err := LoadCustomCommands(base, map[string]bool{"new": true, "help": true})
	if err != nil || len(cmds) != 1 {
		t.Fatalf("want 1 command, got %d err=%v", len(cmds), err)
	}
	if cmds[0].Name != "test" || cmds[0].Desc != "跑测试并修失败" {
		t.Fatalf("bad parse: %+v", cmds[0])
	}
	got := ExpandCommand(cmds[0].Template, "只看 internal/config")
	if !strings.Contains(got, "用户补充:只看 internal/config") || strings.Contains(got, "{{arg}}") || strings.Contains(got, "{{selection}}") {
		t.Fatalf("展开结果错误: %q", got)
	}
	if strings.Contains(got, "选中:") == false {
		t.Fatalf("selection 预留位应替换为空字符串: %q", got)
	}
}

// 评审 #55 修复回归:模板没有 {{arg}} 占位符时,参数接在模板尾而不是静默丢弃。
func TestExpandCommandAppendsArgWithoutPlaceholder(t *testing.T) {
	got := ExpandCommand("帮我跑全部测试,有失败就修。", "--short -count=1")
	if !strings.HasSuffix(got, "--short -count=1") || !strings.Contains(got, "帮我跑全部测试") {
		t.Fatalf("无占位符的模板应把参数接在模板尾: %q", got)
	}
	if got := ExpandCommand("固定提示词。", ""); got != "固定提示词。" {
		t.Fatalf("空参数不应拼接: %q", got)
	}
	if got := ExpandCommand("参数在内:{{arg}}。", "x"); got != "参数在内:x。" {
		t.Fatalf("有占位符时参数不应重复拼接: %q", got)
	}
}

func TestLoadCustomCommandsFrontMatter(t *testing.T) {
	base := writeToml(t, "")
	writeCommand(t, base, "fm.md", "---\ndescription: 前端描述\n---\n正文 {{arg}}\n")
	cmds, err := LoadCustomCommands(base, nil)
	if err != nil || len(cmds) != 1 || cmds[0].Desc != "前端描述" {
		t.Fatalf("front-matter 解析失败: %+v err=%v", cmds, err)
	}
	if strings.Contains(cmds[0].Template, "description") {
		t.Fatalf("front-matter 不能进正文: %q", cmds[0].Template)
	}
}

func TestLoadCustomCommandsRejectsBadInput(t *testing.T) {
	for _, tc := range []struct {
		name, file, body, want string
	}{
		{"conflict", "new.md", "# 冲突\n正文", "冲突"},
		{"bad-name", "Bad_Name.md", "# 坏名\n正文", "非法"},
		{"unknown-placeholder", "bad.md", "# 坏占位\n{{typo}}", "未知占位符"},
		{"no-heading", "nohead.md", "没有标题", "首行必须"},
		{"unclosed-front", "front.md", "---\ndescription: x\n正文", "未闭合"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := writeToml(t, "")
			writeCommand(t, base, tc.file, tc.body)
			_, err := LoadCustomCommands(base, map[string]bool{"new": true})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestLoadCustomCommandsDisabledAndMissingDir(t *testing.T) {
	base := writeToml(t, "[agent]\ncustom_commands = false\n")
	writeCommand(t, base, "off.md", "# 关闭\n正文")
	if cmds, err := LoadCustomCommands(base, nil); err != nil || len(cmds) != 0 {
		t.Fatalf("开关关闭应零命令: %d err=%v", len(cmds), err)
	}
	empty := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", empty)
	if cmds, err := LoadCustomCommands(empty, nil); err != nil || cmds != nil {
		t.Fatalf("目录不存在应零开销: %v err=%v", cmds, err)
	}
}
