package tools

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/permission"
)

// hookLog 记录 CommandHooks 的回调(#48 测试用)。
type hookLog struct {
	mu       sync.Mutex
	chunks   []string
	timeout  bool
	bgs      []int
	finished []int
}

func (h *hookLog) Started(int, string) {}
func (h *hookLog) Chunk(_ int, line string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.chunks = append(h.chunks, line)
}
func (h *hookLog) TimeoutSoon(int, time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.timeout = true
}
func (h *hookLog) Backgrounded(_ int, id int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.bgs = append(h.bgs, id)
}
func (h *hookLog) Finished(_ int, bgID, _ int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.finished = append(h.finished, bgID)
}
func (h *hookLog) snapshot() ([]string, bool, []int, []int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.chunks...), h.timeout, append([]int(nil), h.bgs...), append([]int(nil), h.finished...)
}

func allowAllGate() *permission.Gate {
	return permission.NewGate(permission.ModeYolo, permission.Rules{},
		func(permission.Request, string) (bool, bool) { return true, false }, nil)
}

// 流式:每行到达即回调,且回传模型的仍是既有截断口径(#48)。
func TestCommandStreamsLinesAndKeepsTruncation(t *testing.T) {
	h := &hookLog{}
	r := NewCommandRunner(WithCommandHooks(h))
	tool := r.NewTool(t.TempDir(), allowAllGate())
	// 输出 3 行;sh 的 printf 逐行写出。
	out, isErr := tool.Run(context.Background(), map[string]any{
		"command": "printf 'alpha\\nbeta\\ngamma\\n'",
	})
	if isErr {
		t.Fatalf("不该报错: %s", out)
	}
	chunks, _, _, _ := h.snapshot()
	if len(chunks) != 3 || chunks[0] != "alpha" || chunks[2] != "gamma" {
		t.Fatalf("流式行数/顺序不对: %q", chunks)
	}
	if !strings.HasPrefix(out, "[exit 0]\n") || !strings.Contains(out, "gamma") {
		t.Fatalf("回传结果口径变了: %q", out)
	}
	if config.MaxToolLines < 1 {
		t.Fatal("MaxToolLines 配置异常")
	}
}

// 超时转后台:进程不杀,工具立即返回任务号;kill 后收到完成通知(#48)。
func TestCommandTimeoutGoesBackgroundAndKill(t *testing.T) {
	h := &hookLog{}
	r := NewCommandRunner(WithCommandTimeout(200*time.Millisecond), WithCommandHooks(h))
	tool := r.NewTool(t.TempDir(), allowAllGate())
	start := time.Now()
	out, isErr := tool.Run(context.Background(), map[string]any{"command": "sleep 5"})
	if isErr {
		t.Fatalf("转后台不是错误: %s", out)
	}
	if !strings.Contains(out, "已转后台任务 #1") {
		t.Fatalf("返回文案不对: %q", out)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("转后台应立即返回,耗时 %v", time.Since(start))
	}
	if r.Background().Live() != 1 {
		t.Fatalf("应有 1 个活后台任务")
	}
	_, _, bgs, _ := h.snapshot()
	if len(bgs) != 1 || bgs[0] != 1 {
		t.Fatalf("Backgrounded 回调不对: %v", bgs)
	}
	if err := r.Background().Kill(1); err != nil {
		t.Fatalf("kill: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool {
		_, _, _, fin := h.snapshot()
		return r.Background().Live() == 0 && len(fin) == 1
	})
}

// 超时前 5s 提示:超时 > 5s 时触发 TimeoutSoon(#48)。
func TestCommandTimeoutSoonHint(t *testing.T) {
	h := &hookLog{}
	// 5.3s 超时,0.3s 触发提示;命令 5s 后自然结束,不转后台。
	r := NewCommandRunner(WithCommandTimeout(5300*time.Millisecond), WithCommandHooks(h))
	tool := r.NewTool(t.TempDir(), allowAllGate())
	done := make(chan struct{})
	go func() {
		tool.Run(context.Background(), map[string]any{"command": "sleep 0.35"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("命令未结束")
	}
	_, soon, _, _ := h.snapshot()
	if !soon {
		t.Fatal("应触发超时前提示")
	}
}

// task_output / list_background_tasks:转后台后模型能读回完整输出与状态。
// 动机:此前转后台只返回一句提示,长命令的输出等于丢了。
func TestCommandBackgroundOutputReadable(t *testing.T) {
	r := NewCommandRunner(WithCommandTimeout(200 * time.Millisecond))
	dir := t.TempDir()
	tool := r.NewTool(dir, allowAllGate())
	out, _ := tool.Run(context.Background(), map[string]any{"command": "sleep 0.5; echo RESULT_LINE; echo ERR_LINE 1>&2; exit 3"})
	if !strings.Contains(out, "task_output id=1") {
		t.Fatalf("转后台提示应指明 task_output 用法: %q", out)
	}
	lst, _ := r.NewListTool().Run(context.Background(), nil)
	if !strings.Contains(lst, "#1 [运行中]") {
		t.Fatalf("运行中状态不对: %q", lst)
	}
	outTool := r.NewOutputTool()
	live, isErr := outTool.Run(context.Background(), map[string]any{"id": 1})
	if isErr || !strings.Contains(live, "运行中") {
		t.Fatalf("运行中读取: %q err=%v", live, isErr)
	}
	waitFor(t, 3*time.Second, func() bool { return r.Background().Live() == 0 })
	done, isErr := outTool.Run(context.Background(), map[string]any{"id": float64(1)}) // JSON 解码常见 float64
	if isErr || !strings.Contains(done, "已完成 exit 3") || !strings.Contains(done, "RESULT_LINE") ||
		!strings.Contains(done, "[stderr]\nERR_LINE") {
		t.Fatalf("完成后读取: %q err=%v", done, isErr)
	}
	lst, _ = r.NewListTool().Run(context.Background(), nil)
	if !strings.Contains(lst, "#1 [已完成 exit 3]") || !strings.Contains(lst, "RESULT_LINE") {
		t.Fatalf("完成后列表: %q", lst)
	}
	if miss, isErr := outTool.Run(context.Background(), map[string]any{"id": 99}); !isErr || !strings.Contains(miss, "没有后台任务 #99") {
		t.Fatalf("不存在的任务应报错: %q %v", miss, isErr)
	}
	if none, _ := NewCommandRunner().NewListTool().Run(context.Background(), nil); none != "没有后台任务。" {
		t.Fatalf("空表: %q", none)
	}
}

// 等待中的 Esc/Ctrl-C 打断仍杀进程(#48:现语义保留)。
func TestCommandContextCancelKills(t *testing.T) {
	h := &hookLog{}
	r := NewCommandRunner(WithCommandTimeout(10*time.Second), WithCommandHooks(h))
	tool := r.NewTool(t.TempDir(), allowAllGate())
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	out, _ := tool.Run(ctx, map[string]any{"command": "sleep 5"})
	if !strings.Contains(out, "中断") {
		t.Fatalf("中断返回文案不对: %q", out)
	}
	if r.Background().Live() != 0 {
		t.Fatal("被打断的命令不该转后台")
	}
}

// 交互式命令直接拒绝,不分配 PTY(#48)。
func TestCommandRejectsInteractive(t *testing.T) {
	r := NewCommandRunner()
	tool := r.NewTool(t.TempDir(), allowAllGate())
	for _, cmd := range []string{"top", "vim foo.txt", "tail -f /var/log/x", "FOO=1 htop"} {
		out, isErr := tool.Run(context.Background(), map[string]any{"command": cmd})
		if !isErr || !strings.Contains(out, "TTY") {
			t.Fatalf("交互式命令 %q 应被拒绝: isErr=%v out=%q", cmd, isErr, out)
		}
	}
}

func waitFor(t *testing.T, limit time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}

// 交互命令检测(评审修复):sudo/&&/sh -c 一类的常见逃逸都要拦下。
func TestInteractiveCommandDetection(t *testing.T) {
	r := NewCommandRunner()
	deny := []string{
		"vim file.go",             // 直接
		"sudo vim /etc/hosts",     // sudo 前缀
		"cd /tmp && top",          // 分段
		"bash -c top",             // sh -c 无引号
		"sh -c \"htop\"",          // sh -c 带引号
		"bash -c 'watch ls'",      // 嵌套引号
		"make || less log.txt",    // || 分段
		"tail -f app.log",         // 跟随输出
		"env PAGER=less less big", // env 前缀 + VAR= 对
	}
	for _, cmd := range deny {
		if why := r.interactiveCommand(cmd); why == "" {
			t.Errorf("%q 应被识别为交互命令", cmd)
		}
	}
	allow := []string{
		"echo hi", "go test ./...", "ls -la", "cat a.go | head -5",
		"VAR=x ./run.sh", "topless scanner", // 词形相近但不是命令名
	}
	for _, cmd := range allow {
		if why := r.interactiveCommand(cmd); why != "" {
			t.Errorf("%q 不该被拦(%s)", cmd, why)
		}
	}
}

// 用户追加的交互命令黑名单(评审 #17:配置口)。
func TestInteractiveExtraCommands(t *testing.T) {
	r := NewCommandRunner(WithInteractiveExtra([]string{"psql", " /usr/bin/mysql "}))
	for _, cmd := range []string{"psql -h db", "mysql -u root", "/usr/local/bin/psql"} {
		if why := r.interactiveCommand(cmd); why == "" {
			t.Errorf("%q 应被追加表拦下", cmd)
		}
	}
	if why := r.interactiveCommand("echo psql"); why != "" {
		t.Errorf("参数里出现命令名不该拦(%s)", why)
	}
}
