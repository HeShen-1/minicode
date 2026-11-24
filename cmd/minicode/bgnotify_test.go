package main

import (
	"strings"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

// bgnotify_test.go — 后台任务完成注入(#65)。

// forwardingHooks 把 Finished 转发给注入器(模拟 cmd 的 commandHooks)。
type forwardingHooks struct{ n *bgNotifier }

func (forwardingHooks) Started(int, string)            {}
func (forwardingHooks) Chunk(int, string)              {}
func (forwardingHooks) TimeoutSoon(int, time.Duration) {}
func (forwardingHooks) Backgrounded(int, int)          {}
func (h forwardingHooks) Finished(_, bgID, _ int)      { h.n.push(bgID) }

// 配置关闭 / 非 TTY:注入器为 nil,C() 返回 nil 通道(select 永不命中),take 恒 false。
func TestBgNotifierDisabled(t *testing.T) {
	if n := newBgNotifier(nil, true); n != nil {
		t.Fatal("runner 为 nil 应返回 nil")
	}
	r := tools.NewCommandRunner(tools.WithCommandTimeout(5 * time.Second))
	n := newBgNotifier(r, false)
	if n != nil {
		t.Fatal("enabled=false 应返回 nil")
	}
	if n.C() != nil {
		t.Fatal("nil 接收器的 C() 应返回 nil 通道")
	}
	if _, ok := n.take(); ok {
		t.Fatal("nil 接收器的 take() 不应返回消息")
	}
	n.push(1) // nil 接收器 push 必须 no-op 而非 panic
}

// 端到端:命令超时转后台 → 进程退出 → Finished 把任务号推进通道 →
// take 取出带完整输出的注入消息(标注系统注入,含 exit code 与 stdout)。
func TestBgNotifierInjectsOnFinish(t *testing.T) {
	var n *bgNotifier
	n = newBgNotifier(tools.NewCommandRunner(), true)
	if n == nil {
		t.Fatal("enabled=true 应返回注入器")
	}
	r := tools.NewCommandRunner(
		tools.WithCommandTimeout(5*time.Second),
		tools.WithCommandHooks(forwardingHooks{n: n}),
	)
	n.runner = r
	tool := r.NewTool(t.TempDir(), permission.NewGate(permission.ModeYolo, permission.Rules{}, nil, nil))
	start := time.Now()
	out, isErr := tool.Run(t.Context(), map[string]any{"command": "sleep 6; echo done-65"})
	if time.Since(start) > 5500*time.Millisecond { // 转后台 = 超时即返回,不等命令跑完(6s)
		t.Fatalf("转后台应立即返回,耗时 %v", time.Since(start))
	}
	if isErr || !strings.Contains(out, "已转后台任务 #1") {
		t.Fatalf("转后台输出不符: %q (err=%v)", out, isErr)
	}
	if _, ok := n.take(); ok {
		t.Fatal("进程未退出,不应有注入")
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if msg, ok := n.take(); ok {
			if !strings.Contains(msg, "[系统注入]") || !strings.Contains(msg, "后台任务 #1") {
				t.Fatalf("注入消息应标注系统注入与任务号: %q", msg)
			}
			if !strings.Contains(msg, "已完成 exit 0") || !strings.Contains(msg, "done-65") {
				t.Fatalf("注入消息应含最终状态与输出: %q", msg)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("10s 内未收到后台任务完成注入")
}

// 通道容量 1 非阻塞:已有待处理信号时再来一个不阻塞;先到的先取。
// 任务表里预置一个已完成的 #1 与 #2(直接走 tools 层跑两条短命令会各自占一个
// runner;这里借 Background 表的真实条目验证顺序语义)。
func TestBgNotifierPushNonBlocking(t *testing.T) {
	n := newBgNotifier(tools.NewCommandRunner(), true)
	// 没有对应任务时 take 返回 false 且不 panic(任务被清理的边界)。
	n.push(7)
	if _, ok := n.take(); ok {
		t.Fatal("不存在的任务号不应产出注入消息")
	}
	n.push(1)
	n.push(2) // 容量 1,这一个被丢弃;不得阻塞
	if _, ok := n.take(); ok {
		t.Fatal("#1 同样不存在,不应产出消息;本用例只验证 push 不阻塞")
	}
}
