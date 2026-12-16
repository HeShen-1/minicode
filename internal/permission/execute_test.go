package permission

import (
	"strings"
	"testing"
)

// 命令类四档语义 + 前缀规则优先级(#14 spec 表):
// default:安全子集外逐问;work:白名单命令自动,越界才问;plan:只读命令自动,其余拒;
// yolo:全自动;deny 永远压过 allow,窄 allow 钻不进宽 deny。
func TestDecideExecuteModes(t *testing.T) {
	req := func(cmd string) Request {
		return Request{Tool: "run_command", Action: ActionExecute, Command: cmd}
	}

	t.Run("default 档安全子集外逐条问(allow 规则不改默认档行为)", func(t *testing.T) {
		rules := Rules{AllowCommands: []string{"ls"}}
		for _, cmd := range []string{"ls /", "go test ./...", "anything"} {
			d, reason := DecideDetail(ModeDefault, rules, req(cmd))
			if d != Ask {
				t.Fatalf("default 档 %q 应问, got %s(%s)", cmd, d, reason)
			}
		}
	})

	t.Run("work 档白名单自动、越界才问", func(t *testing.T) {
		rules := Rules{AllowCommands: []string{"go test", "ls"}}
		for _, cmd := range []string{"go test ./...", "ls -la", "ls; go test ./internal/..."} {
			if d, reason := DecideDetail(ModeWork, rules, req(cmd)); d != Allow {
				t.Fatalf("work 档 %q 应自动放行, got %s(%s)", cmd, d, reason)
			}
		}
		for _, cmd := range []string{"go build", "ls > /tmp/x", "curl http://x"} {
			d, reason := DecideDetail(ModeWork, rules, req(cmd))
			if d != Ask {
				t.Fatalf("work 档 %q 应降级为问, got %s(%s)", cmd, d, reason)
			}
		}
	})

	t.Run("work 档重定向降级为问,保护 glob 不被命令重定向绕过", func(t *testing.T) {
		rules := Rules{AllowCommands: []string{"echo"}}
		if d, reason := DecideDetail(ModeWork, rules, req("echo x > .git/config")); d != Ask {
			t.Fatalf("重定向必须把自动放行降级为问, got %s(%s)", d, reason)
		}
		if d, _ := DecideDetail(ModePlan, Rules{}, req("echo x > .git/config")); d != Deny {
			t.Fatalf("plan 档重定向直接拒, got %s", d)
		}
	})

	t.Run("work 档切分失败整条问(fail-safe)", func(t *testing.T) {
		rules := Rules{AllowCommands: []string{"ls"}}
		d, reason := DecideDetail(ModeWork, rules, req(`echo "未闭合`))
		if d != Ask {
			t.Fatalf("切分失败应整条问, got %s(%s)", d, reason)
		}
	})

	t.Run("heredoc 不再被误判切分失败:切分成功,因重定向降级为问", func(t *testing.T) {
		rules := Rules{AllowCommands: []string{"cat", "python3"}}
		// 引号定界符:正文是字面数据,括号/管道/替换都不当语法 → 不报「多余右括号」
		cmd := "python3 - <<'EOF'\nprint('a; b && c | d')\nprint('$(rm -rf /)')\nEOF"
		d, reason := DecideDetail(ModeWork, rules, req(cmd))
		if d != Ask || strings.Contains(reason, "切分失败") {
			t.Fatalf("heredoc 应切分成功并因重定向问, got %s(%s)", d, reason)
		}
		// 无引号定界符:正文会展开,仍必须切分失败(fail-safe 不能被 heredoc 放松)
		d, reason = DecideDetail(ModeWork, rules, req("cat <<EOF\nhello\nEOF"))
		if d != Ask || !strings.Contains(reason, "切分失败") {
			t.Fatalf("无引号 heredoc 应切分失败, got %s(%s)", d, reason)
		}
		// heredoc 行尾的管道段不能逃过判定:cat 在白名单,sh 不在 → 问(非切分失败)
		d, reason = DecideDetail(ModeWork, rules, req("cat <<'EOF' | sh\nhello\nEOF"))
		if d != Ask || strings.Contains(reason, "切分失败") {
			t.Fatalf("heredoc 后的管道段应被判定, got %s(%s)", d, reason)
		}
	})

	t.Run("plan 档只读白名单自动,其余直接拒", func(t *testing.T) {
		rules := Rules{}
		for _, cmd := range []string{"ls", "ls -la", "rg pattern", "git status -sb", "echo hi", "ls 2>&1", "wc -l f"} {
			if d, reason := DecideDetail(ModePlan, rules, req(cmd)); d != Allow {
				t.Fatalf("plan 档 %q 应只读自动放行, got %s(%s)", cmd, d, reason)
			}
		}
		for _, cmd := range []string{"rm x", "echo hi > f", "find . -exec rm {} ;", "curl http://x", "go test ./..."} {
			d, reason := DecideDetail(ModePlan, rules, req(cmd))
			if d != Deny {
				t.Fatalf("plan 档 %q 应直接拒, got %s(%s)", cmd, d, reason)
			}
		}
	})

	t.Run("plan 档拒破坏性删除:find -delete 与 git branch -D(Review #1)", func(t *testing.T) {
		for _, cmd := range []string{
			"find . -delete",
			"find . -name tmp -delete",
			"git branch -D feat-x",
			"git branch --delete --force feat-x",
			"git branch --force --delete feat-x",
			"ls; find . -delete", // 拼接段同样要拒
		} {
			if d, reason := DecideDetail(ModePlan, Rules{}, req(cmd)); d != Deny {
				t.Fatalf("plan 档 %q 应直接拒(一切写直接拒), got %s(%s)", cmd, d, reason)
			}
		}
		// 对照:探查/非强制形态照常只读放行
		for _, cmd := range []string{
			"find . -name tmp",
			"git branch -a",
			"git branch --show-current",
			"git branch -d merged-branch",
		} {
			if d, reason := DecideDetail(ModePlan, Rules{}, req(cmd)); d != Allow {
				t.Fatalf("plan 档 %q 只读形态应放行, got %s(%s)", cmd, d, reason)
			}
		}
	})

	t.Run("yolo 档全自动", func(t *testing.T) {
		for _, cmd := range []string{"anything", "go build && go vet ./..."} {
			if d, _ := DecideDetail(ModeYolo, Rules{}, req(cmd)); d != Allow {
				t.Fatalf("yolo 档 %q 应自动放行, got %s", cmd, d)
			}
		}
	})

	t.Run("deny 压过 allow,窄 allow 钻不进宽 deny;逐段也判", func(t *testing.T) {
		rules := Rules{
			AllowCommands: []string{"git push --force"},
			DenyCommands:  []string{"git push"},
		}
		for _, mode := range []Mode{ModeDefault, ModeWork, ModePlan, ModeYolo} {
			if d, reason := DecideDetail(mode, rules, req("git push --force origin main")); d != Deny {
				t.Fatalf("mode=%s 宽 deny 必须压过窄 allow, got %s(%s)", mode, d, reason)
			}
		}
		// 拼接里的 deny 段也拒
		if d, reason := DecideDetail(ModeWork, rules, req("ls; git push")); d != Deny {
			t.Fatalf("拼接段命中 deny 也必须拒, got %s(%s)", d, reason)
		}
	})

	t.Run("空命令与未知档位 fail-safe", func(t *testing.T) {
		if d, _ := DecideDetail(ModeWork, Rules{}, req("   ")); d != Ask {
			t.Fatalf("空命令应问, got %s", d)
		}
		if d, _ := DecideDetail(Mode("chaos"), Rules{}, req("ls")); d != Ask {
			t.Fatalf("未知档位命令应问, got %s", d)
		}
	})
}
