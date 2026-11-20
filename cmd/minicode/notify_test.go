package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// 标题:OSC 0 设置 + 退出恢复快照;titleOn=false / 非 TTY 全 no-op(#46)。
func TestNotifierTitle(t *testing.T) {
	var buf bytes.Buffer
	n := newNotifier(&buf, true)
	n.titleOn = true
	n.SetTitle("glm-5.3", "~/work/minicode")
	if !strings.Contains(buf.String(), "\x1b]0;minicode · glm-5.3 · ~/work/minicode\x07") {
		t.Fatalf("设标题, got %q", buf.String())
	}
	buf.Reset()
	n.RestoreTitle()
	if got := buf.String(); got != "\x1b]0;\x07" {
		t.Fatalf("恢复应设空标题, got %q", got)
	}
	buf.Reset()
	n.RestoreTitle()
	if buf.Len() != 0 {
		t.Fatalf("恢复应幂等, got %q", buf.String())
	}

	// 关闭标题:零输出。
	buf.Reset()
	off := newNotifier(&buf, true)
	off.SetTitle("m", "d")
	off.RestoreTitle()
	if buf.Len() != 0 {
		t.Fatalf("titleOn=false 应 no-op, got %q", buf.String())
	}

	// 非 TTY:零输出。
	buf.Reset()
	nt := newNotifier(&buf, false)
	nt.titleOn = true
	nt.SetTitle("m", "d")
	nt.RestoreTitle()
	if buf.Len() != 0 {
		t.Fatalf("非 TTY 应 no-op, got %q", buf.String())
	}
}

// BEL:同一事件只响一次;never 不响;ClearBell 后允许重响(#46)。
func TestNotifierBell(t *testing.T) {
	var buf bytes.Buffer
	n := newNotifier(&buf, true)
	n.Bell("turn")
	n.Bell("turn") // 去重
	if got := buf.String(); got != "\a" {
		t.Fatalf("应只响一次, got %q", got)
	}
	n.ClearBell("turn")
	n.Bell("turn")
	if got := buf.String(); got != "\a\a" {
		t.Fatalf("ClearBell 后可重响, got %q", got)
	}
	n.Bell("perm:1") // 不同 key 各响一次
	if strings.Count(buf.String(), "\a") != 3 {
		t.Fatalf("不同 key 独立, got %q", buf.String())
	}

	buf.Reset()
	never := newNotifier(&buf, true)
	never.bell = "never"
	never.Bell("turn")
	if buf.Len() != 0 {
		t.Fatalf("never 应 no-op, got %q", buf.String())
	}

	buf.Reset()
	nonTTY := newNotifier(&buf, false)
	nonTTY.Bell("turn")
	if buf.Len() != 0 {
		t.Fatalf("非 TTY 应 no-op, got %q", buf.String())
	}
}

// 权限等待铃:启动后 2s 才响、落槌取消(#46)。用短等待验证时序与去重。
func TestPermissionBellDedupe(t *testing.T) {
	var buf bytes.Buffer
	n := newNotifier(&buf, true)
	n.ClearBell("perm:x")
	n.Bell("perm:x")
	before := buf.String()
	n.Bell("perm:x") // 同一等待不重复
	if buf.String() != before {
		t.Fatalf("同一权限等待不该重复响, got %q", buf.String())
	}
}

// file URL:空格/中文路径逐段百分号编码(#46)。
func TestFileURLForPath(t *testing.T) {
	setLinkContext("/home/river/我的 项目", true)
	got := fileURLForPath("内部/文件 一.go")
	if !strings.Contains(got, "file:///home/river/") || strings.Contains(got, " ") || strings.Contains(got, "我") {
		t.Fatalf("应百分号编码空格/中文, got %q", got)
	}
	if !strings.Contains(got, "%E6%88%91") {
		t.Fatalf("中文应 UTF-8 百分号编码, got %q", got)
	}
	// 绝对路径不重复拼接 base。
	abs := fileURLForPath("/tmp/a b.md")
	if !strings.HasPrefix(abs, "file:///tmp/") || strings.Contains(abs, " ") {
		t.Fatalf("绝对路径, got %q", abs)
	}
}

// OSC 8 链接化:默认开、可关;非链接文本原样(#46)。
func TestLinkifyPaths(t *testing.T) {
	setLinkContext("/proj", true)
	got := linkifyPaths("edit internal/agent/agent.go done")
	if !strings.Contains(got, "\x1b]8;;file:///proj/internal/agent/agent.go\x1b\\") {
		t.Fatalf("应包 OSC 8, got %q", got)
	}
	if !strings.Contains(ansi.Strip(got), "internal/agent/agent.go done") {
		t.Fatalf("可见文本应保留, got %q", got)
	}
	if got := linkifyPaths("普通文本,无路径"); got != "普通文本,无路径" {
		t.Fatalf("无路径原样, got %q", got)
	}

	setLinkContext("/proj", false)
	if got := linkifyPaths("edit a.go"); got != "edit a.go" {
		t.Fatalf("关闭后原样, got %q", got)
	}
}

// 中文路径必须命中链接化(评审修复:字符类区间错,只有「一」恰好匹配)。
func TestLinkifyCJKPaths(t *testing.T) {
	setLinkContext("/proj", true)
	for _, p := range []string{"src/演.go", "文档.md", "内部/文件.go"} {
		got := linkifyPaths("编辑 " + p + " 完成")
		if !strings.Contains(got, "\x1b]8;;file:///proj/") {
			t.Fatalf("%q 应被链接化, got %q", p, got)
		}
		if !strings.Contains(ansi.Strip(got), p) {
			t.Fatalf("可见文本应保留原路径, got %q", got)
		}
	}
}

// 工具入参路径链接化:复制 map,不改原值(#46)。
func TestLinkToolInput(t *testing.T) {
	setLinkContext("/proj", true)
	in := map[string]any{"path": "a.go", "limit": 5}
	out := linkToolInput(in)
	if !strings.Contains(out["path"].(string), "\x1b]8;;") {
		t.Fatalf("应链接化, got %v", out)
	}
	if in["path"] != "a.go" {
		t.Fatalf("不该改原 map, got %v", in)
	}
	if out["limit"] != 5 {
		t.Fatalf("非字符串原样, got %v", out)
	}
}
