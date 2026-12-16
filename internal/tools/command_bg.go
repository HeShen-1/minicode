package tools

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// BackgroundJobs 追踪所有超时转后台的命令(#48)。/tasks 面板、退出确认都
// 消费它。完成的任务保留在表里(带 exit code),便于回看;k 只杀活着的。
type BackgroundJobs struct {
	mu   sync.Mutex
	next int
	jobs map[int]*bgJob
}

type bgJob struct {
	ID         int
	jobID      int // 对应的 run_command 调用(显示层块绑定用)
	Command    string
	Started    time.Time
	process    *os.Process
	stdout     *streamCollector
	stderr     *streamCollector
	done       bool
	exitCode   int
	finishedAt time.Time
}

// BackgroundInfo 是 BackgroundJobs 的导出快照(给 /tasks 渲染,#48)。
type BackgroundInfo struct {
	ID       int
	Command  string
	Elapsed  time.Duration
	Tail     []string // 输出尾部 5 行(stdout + stderr 合看)
	Done     bool
	ExitCode int
}

func NewBackgroundJobs() *BackgroundJobs {
	return &BackgroundJobs{jobs: make(map[int]*bgJob)}
}

func (b *BackgroundJobs) add(command string, jobID int, p *os.Process, out, err *streamCollector, started time.Time) *bgJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	j := &bgJob{ID: b.next, jobID: jobID, Command: command, Started: started, process: p, stdout: out, stderr: err}
	b.jobs[j.ID] = j
	return j
}

func (b *BackgroundJobs) finish(id, code int, _ error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if j := b.jobs[id]; j != nil {
		j.done, j.exitCode, j.finishedAt = true, code, time.Now()
	}
}

// List 返回全部任务快照,按 ID 升序(#48)。
func (b *BackgroundJobs) List() []BackgroundInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]BackgroundInfo, 0, len(b.jobs))
	for _, j := range b.jobs {
		end := time.Now()
		if j.done {
			end = j.finishedAt
		}
		out = append(out, BackgroundInfo{
			ID: j.ID, Command: j.Command, Elapsed: end.Sub(j.Started),
			Tail: tailCombined(j.stdout, j.stderr, 5), Done: j.done, ExitCode: j.exitCode,
		})
	}
	sort.Slice(out, func(i, k int) bool { return out[i].ID < out[k].ID })
	return out
}

// Live 返回仍在运行的任务数(#48):退出确认据此决定是否提示。
func (b *BackgroundJobs) Live() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, j := range b.jobs {
		if !j.done {
			n++
		}
	}
	return n
}

// LiveIDs 返回仍在运行的任务 id(#48):孤儿化时提示用户。
func (b *BackgroundJobs) LiveIDs() []int {
	b.mu.Lock()
	defer b.mu.Unlock()
	var ids []int
	for _, j := range b.jobs {
		if !j.done {
			ids = append(ids, j.ID)
		}
	}
	sort.Ints(ids)
	return ids
}

// LiveTask 是活后台任务的 id + 系统 pid(#48:孤儿化提示要给出 pid)。
type LiveTask struct {
	ID  int
	PID int
}

// LiveTasks 返回全部活任务的 id/pid(#48)。
func (b *BackgroundJobs) LiveTasks() []LiveTask {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []LiveTask
	for _, j := range b.jobs {
		if !j.done {
			out = append(out, LiveTask{ID: j.ID, PID: j.process.Pid})
		}
	}
	sort.Slice(out, func(i, k int) bool { return out[i].ID < out[k].ID })
	return out
}

// Kill 杀掉一个后台任务(#48);已完成的任务是 no-op。
func (b *BackgroundJobs) Kill(id int) error {
	b.mu.Lock()
	j := b.jobs[id]
	if j == nil {
		b.mu.Unlock()
		return fmt.Errorf("后台任务 #%d 不存在", id)
	}
	done, proc := j.done, j.process
	b.mu.Unlock()
	if done || proc == nil {
		return nil
	}
	return killProcessGroup(proc)
}

// KillAll 退出 REPL 时杀掉全部活任务(#48,用户选 y)。
func (b *BackgroundJobs) KillAll() {
	for _, id := range b.LiveIDs() {
		_ = b.Kill(id)
	}
}

// output 返回后台任务 #id 的完整输出快照(给 task_output 工具):状态行 +
// stdout + stderr,与 commandResult 同一截断口径(history.Truncate)。
// 不存在返回 ok=false。
func (b *BackgroundJobs) output(ctx context.Context, id int) (string, bool) {
	b.mu.Lock()
	j := b.jobs[id]
	if j == nil {
		b.mu.Unlock()
		return "", false
	}
	state := "运行中"
	if j.done {
		state = fmt.Sprintf("已完成 exit %d", j.exitCode)
	}
	body := j.stdout.text()
	if s := j.stderr.text(); s != "" {
		body += "\n[stderr]\n" + s
	}
	b.mu.Unlock()
	return Truncate(ctx, fmt.Sprintf("[后台任务 #%d %s] %s\n%s", id, state, j.Command, strings.TrimRight(body, "\n"))), true
}

// Output 是 output 的导出形态:REPL 的后台任务注入(#65)在任务完成时
// 读取同一份输出去组装注入消息——与 task_output 工具同一口径。
func (b *BackgroundJobs) Output(id int) (string, bool) { return b.output(context.Background(), id) }

// tailCombined 合并两个 collector 的最近 n 行,并标注来源(#48)。
func tailCombined(out, errOut *streamCollector, n int) []string {
	a, b := out.tail(n), errOut.tail(n)
	merged := make([]string, 0, len(a)+len(b))
	merged = append(merged, a...)
	for _, line := range b {
		merged = append(merged, "[stderr] "+line)
	}
	if len(merged) > n {
		merged = merged[len(merged)-n:]
	}
	return merged
}
