package main

import (
	"bytes"
	"os"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/theme"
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
	src := newLineSource(inR, &out)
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
	src := newLineSource(inR, &out) // 非 TTY:不装配 box,走文本路径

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
	b.th = theme.Spectrum()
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
