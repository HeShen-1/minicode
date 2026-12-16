package permission

import (
	"testing"
	"time"
)

// 归一行为是「总是同意」的授权边界,逐条钉死:表内取「工具 子命令」,
// 表外/旗标位/切分失败退回原文(fail-safe)。见 subcommand.go 的 why。
func TestGrantScope(t *testing.T) {
	cases := []struct{ in, want string }{
		{"git commit -m x", "git commit"},
		{"go test ./...", "go test"},
		{"go build ./...", "go build"},
		{"ls -la", "ls -la"},                               // 表外:参数即风险,原文
		{"git", "git"},                                     // 单词:原文
		{"git -c x=y commit", "git -c x=y commit"},         // 全局旗标在前:原文
		{"FOO=1 git commit -m x", "FOO=1 git commit -m x"}, // env 赋值不扩大授权
		{"echo 'unterminated", "echo 'unterminated"},       // 切分失败:原文
	}
	for _, c := range cases {
		if got := grantScope(c.in); got != c.want {
			t.Errorf("grantScope(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// 配置表是完整替换:自定义后 git 不再归一(退回原文),表内新工具按子命令归一;
// 子命令位是旗标仍退回原文。
func TestGrantScopeCustomTable(t *testing.T) {
	custom := []string{"rustc"}
	if got := grantScopeFor(custom, "git commit -m x"); got != "git commit -m x" {
		t.Errorf("自定义表应完整替换默认表, git 应退回原文, got %q", got)
	}
	if got, want := grantScopeFor(custom, "rustc --version"), "rustc --version"; got != want {
		t.Errorf("子命令位是旗标应退回原文, got %q", got)
	}
	if got, want := grantScopeFor(custom, "rustc build foo.rs"), "rustc build"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// 空 = 默认表
	if got := grantScopeFor(nil, "git commit -m x"); got != "git commit" {
		t.Errorf("nil 表应走默认表, got %q", got)
	}
	if got := grantScopeFor([]string{}, "git commit -m x"); got != "git commit" {
		t.Errorf("空表应走默认表, got %q", got)
	}
}

// 端到端:同一子命令、不同参数,首次 a 之后 Check 应直接放行(Check →
// hasGrant 持 g.mu 算 grantKey,曾因 grantScopeOf 再取锁而死锁,这里带超时钉死);
// 不同子命令(git push)不在授权内,仍需问。
func TestGrantScopeSessionGrant(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		g := NewGate(ModeDefault, Rules{}, func(Request, string) (bool, bool) { return true, true }, nil)
		req := Request{Tool: "run_command", Action: ActionExecute, Command: "git commit -m a"}
		if !g.Prompt(req, "r") {
			t.Error("首次 Prompt 应放行")
		}
		req.Command = "git commit -m b"
		if d, _ := g.Check(req); d != Allow {
			t.Errorf("a 之后同子命令应直接放行, got %v", d)
		}
		req.Command = "git push"
		if d, _ := g.Check(req); d != Ask {
			t.Errorf("不同子命令不应继承授权, got %v", d)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("死锁:hasGrant 持锁内重复 Lock")
	}
}
