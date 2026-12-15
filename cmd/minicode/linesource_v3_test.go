package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
	"github.com/HeShen-1/minicode/internal/tui"
)

// 等待条件成立(短轮询):并发用例只等状态,不赌固定 sleep。
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

func newTestSource(t *testing.T) (*lineSource, *bytes.Buffer) {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { inR.Close(); inW.Close() })
	var out bytes.Buffer
	src := newLineSource(inR, &out, true)
	src.EnableBox(newInputBox(&out, func() int { return 60 }))
	src.DrawPromptBox()
	return src, &out
}

// ↑↓ 语义(用户 2026-11-23 定):缓冲为空才翻历史;非空单行 ↑↓ 不生效
// (不覆盖草稿);非空多行只在逻辑行间移动光标。
func TestHistoryArrowsOnlyOnEmptyBuffer(t *testing.T) {
	src, _ := newTestSource(t)
	src.history.entries = []string{"one", "two"}
	src.histIdx = len(src.history.entries)

	// 非空单行:↑↓ 不生效,草稿原样。
	src.parser.SetText("draft", -1)
	src.dispatch([]inputEvent{{Kind: evUp}, {Kind: evDown}})
	if got := src.Current(); got != "draft" {
		t.Fatalf("非空缓冲 ↑↓ 不应动, got %q", got)
	}
	if src.histIdx != 2 {
		t.Fatalf("非空缓冲 ↑↓ 不应翻历史, histIdx=%d", src.histIdx)
	}

	// 非空多行:↑↓ 只移光标,缓冲不变。
	src.parser.SetText("l1\nl2l2", -1)
	src.dispatch([]inputEvent{{Kind: evUp}})
	if got := src.Current(); got != "l1\nl2l2" {
		t.Fatalf("多行 ↑ 应只移光标, got %q", got)
	}
	if cur := src.parser.Cursor(); cur != 2 {
		t.Fatalf("多行 ↑ 光标应到首行尾 rune=2, got %d", cur)
	}

	// 空缓冲:↑ 翻历史,↓↓ 越过最新一条回到空缓冲。
	src.parser.SetText("", -1)
	src.dispatch([]inputEvent{{Kind: evUp}})
	if got := src.Current(); got != "two" {
		t.Fatalf("空缓冲 ↑ 取最新历史, got %q", got)
	}
	src.dispatch([]inputEvent{{Kind: evUp}})
	if got := src.Current(); got != "one" {
		t.Fatalf("再↑ 取更旧一条, got %q", got)
	}
	src.dispatch([]inputEvent{{Kind: evDown}, {Kind: evDown}})
	if got := src.Current(); got != "" {
		t.Fatalf("越过最新一条应回到空缓冲, got %q", got)
	}
}

// Ctrl-R 反向搜索:查询词即时匹配,Esc 还原原草稿。
func TestCtrlRSearchAndCancel(t *testing.T) {
	src, _ := newTestSource(t)
	src.history.entries = []string{"git status", "go test ./...", "git log"}
	src.histIdx = len(src.history.entries)
	src.parser.SetText("draft", -1)

	src.dispatch([]inputEvent{{Kind: evCtrlR}})
	// 真实路径由 parser.stepSearch 维护搜索词;这里直接派发事件,手动同步。
	src.parser.search.query = []rune("GIT")
	src.dispatch([]inputEvent{{Kind: evSearchQuery, Text: "GIT"}})
	if got := src.Current(); got != "git log" {
		t.Fatalf("应命中最新一条匹配(大小写不敏感), got %q", got)
	}
	src.dispatch([]inputEvent{{Kind: evSearchNext}})
	if got := src.Current(); got != "git status" {
		t.Fatalf("Ctrl-R 继续向更旧, got %q", got)
	}
	src.dispatch([]inputEvent{{Kind: evSearchCancel}})
	if got := src.Current(); got != "draft" {
		t.Fatalf("Esc 取消应还原草稿, got %q", got)
	}
}

// 行模式权限问询(无 alt-screen):打印文本三段式,按键落槌。
func TestAskPermissionTextMode(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { inR.Close(); inW.Close() }()
	var out bytes.Buffer
	src := newLineSource(inR, &out, true) // 非 TTY:不装配 box,走文本路径

	got := make(chan bool, 1)
	go func() {
		allow, _ := src.AskPermission(permission.Request{Tool: "run_command", Command: "ls"}, "测试")
		got <- allow
	}()
	waitFor(t, "权限问询挂起", src.permissionPending)
	src.dispatch([]inputEvent{{Kind: evKey, Text: "y"}})
	select {
	case allow := <-got:
		if !allow {
			t.Fatal("y 应允许一次")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("权限问询未落槌")
	}
	if !bytes.Contains(out.Bytes(), []byte("[确认]")) || !bytes.Contains(out.Bytes(), []byte("[y=一次/a=总是允许/N=拒绝]")) {
		t.Fatalf("文本三段式提示缺失, got %q", out.String())
	}
}

// alt-screen 权限模态:Esc = 拒绝,模态关闭后输入框复位。
func TestAskPermissionModalEscDenies(t *testing.T) {
	var out bytes.Buffer
	b := newInputBox(&out, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.trans = newTranscript(&out, b.alt.regionTop(), b.alt.regionBottom())
	b.th = theme.Eclipse()
	b.active = true
	src := &lineSource{out: &out, box: b, parser: newInputParser()}
	src.history = newPromptHistory()

	got := make(chan permDecision, 1)
	go func() {
		allow, always := src.AskPermission(permission.Request{
			Tool: "edit_file", RelPath: "a.go", Diff: "-old\n+new",
		}, "plan 档需确认")
		got <- permDecision{allow: allow, always: always}
	}()
	waitFor(t, "模态打开", func() bool { return b.PermissionActive() })
	src.dispatch([]inputEvent{{Kind: evEsc}})
	select {
	case d := <-got:
		if d.allow {
			t.Fatal("Esc 应拒绝")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("模态未落槌")
	}
	if b.PermissionActive() {
		t.Fatal("落槌后模态应关闭")
	}
}

// default 档按 a:Gate 不持久化(#14 default 逐问、不动磁盘),但 always 照常
// 回传 → 落会话 grant;askDecision 打一行提示说明只在本会话生效。work 档 a
// 照旧 (true, true),不打提示。非 TTY 路径,提示走 stderr 不污染 stdout。
func TestAskDecisionAlwaysSessionOnlyInDefault(t *testing.T) {
	newSrc := func() (*lineSource, chan string, *bytes.Buffer) {
		inR, inW, _ := os.Pipe()
		defer inW.Close()
		var out bytes.Buffer
		src := newLineSource(inR, &out, true)
		lines := make(chan string, 1)
		return src, lines, &out
	}
	t.Run("default", func(t *testing.T) {
		src, lines, out := newSrc()
		ask := askDecision(src, lines, func() permission.Mode { return permission.ModeDefault })
		lines <- "a"
		allow, always := ask(permission.Request{Tool: "run_command", Command: "ls"}, "r")
		if !allow || !always {
			t.Fatalf("default 档 a 应为总是允许(会话级), got allow=%v always=%v", allow, always)
		}
		if out.Len() != 0 {
			t.Fatalf("非 TTY 提示应走 stderr,stdout 应为空, got %q", out.String())
		}
	})
	t.Run("work", func(t *testing.T) {
		src, lines, _ := newSrc()
		ask := askDecision(src, lines, func() permission.Mode { return permission.ModeWork })
		lines <- "a"
		if allow, always := ask(permission.Request{Tool: "run_command", Command: "ls"}, "r"); !allow || !always {
			t.Fatalf("work 档 a 应保持总是允许, got %v %v", allow, always)
		}
	})
	t.Run("y 不受影响", func(t *testing.T) {
		src, lines, _ := newSrc()
		ask := askDecision(src, lines, func() permission.Mode { return permission.ModeDefault })
		lines <- "y"
		if allow, always := ask(permission.Request{Tool: "run_command", Command: "ls"}, "r"); !allow || always {
			t.Fatalf("y 应为允许一次, got %v %v", allow, always)
		}
	})
}

// TTY 模态路径(default 档):按 a → 模态选项标「仅本会话」,落槌为总是允许
// (会话 grant,Gate 在这档不持久化),transcript 出口多一行 [提示]。模态走
// OpenPermission,需 box.alt 在场。
func TestAskPermissionDefaultAModalHint(t *testing.T) {
	var out bytes.Buffer
	src := newLineSource(nil, &out, true)
	src.restore = func() {} // 伪装 TTY(IsTTY = restore != nil)
	b := newInputBox(&out, func() int { return 80 })
	b.alt = &altLayout{height: 30, width: 80}
	b.trans = newTranscript(&out, b.alt.regionTop(), b.alt.regionBottom())
	b.th = theme.Eclipse()
	src.EnableBox(b)
	src.setPermMode(func() permission.Mode { return permission.ModeDefault })

	got := make(chan permDecision, 1)
	ask := askDecision(src, nil, func() permission.Mode { return permission.ModeDefault })
	go func() {
		a, al := ask(permission.Request{Tool: "run_command", Command: "ls"}, "r")
		got <- permDecision{allow: a, always: al}
	}()
	waitFor(t, "权限问询挂起", src.permissionPending)
	// #65:范围标在选项上(default 档只落会话授权);键位提示仍完整可见。
	modal := tui.Strip(out.String())
	if !strings.Contains(modal, "总是允许 · 仅本会话") || !strings.Contains(modal, "y/a/N 直按") {
		t.Fatalf("default 档模态应标明「总是允许」仅本会话且键位提示完整: %q", modal)
	}
	src.dispatch([]inputEvent{{Kind: evKey, Text: "a"}})
	select {
	case d := <-got:
		if d.allow != true || d.always != true {
			t.Fatalf("a 在 default 档应为总是允许(会话级), got %+v", d)
		}
		if !strings.Contains(tui.Strip(out.String()), "[提示] default 档「总是允许」只在本会话生效") {
			t.Fatalf("a 后应打一行提示: %q", tui.Strip(out.String()))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("权限问询未落槌")
	}
}

// 权限模态开着时 Shift+Tab 不被吞:信号进 modeKeys、问询仍挂起;换档后
// RefreshPermission 无挂起问询时无事(不 panic)。
func TestPermissionModalLetsShiftTabThrough(t *testing.T) {
	src := newDispatchSrc()
	src.perm = &permWait{ch: make(chan permDecision, 1)}
	src.dispatch([]inputEvent{{Kind: evShiftTab}})
	select {
	case <-src.ModeKeys():
	default:
		t.Fatal("模态里的 Shift+Tab 应放行到 modeKeys")
	}
	if !src.permissionPending() {
		t.Fatal("Shift+Tab 不该落槌权限问询")
	}
	src.finishPermission(true, false)
	src.RefreshPermission() // 已无挂起问询:应为空操作
}
