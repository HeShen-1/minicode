package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
)

type protocolHooks struct {
	hookLog
	job        int
	command    string
	chunkReady chan struct{}
}

func (h *protocolHooks) Started(id int, command string) {
	h.job, h.command = id, command
}

func (h *protocolHooks) Chunk(id int, line string) {
	h.hookLog.Chunk(id, line)
	if h.chunkReady != nil && line == "cancel-ready" {
		close(h.chunkReady)
	}
}

type protocolByteHooks struct {
	*protocolHooks
	testing *testing.T
	bind    bool
	binds   int
	mu      sync.Mutex
	bytes   [2]int
	tails   [2][]byte
}

func (h *protocolByteHooks) BindCommandBytes(id int) func(CommandStream, []byte) {
	h.binds++
	if id != h.job || h.command == "" {
		h.testing.Errorf("BindCommandBytes before Started: id=%d, started=%d", id, h.job)
	}
	if !h.bind {
		return nil
	}
	return func(stream CommandStream, p []byte) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.bytes[stream] += len(p)
		// 保存有界尾部,同时验证借入的字节含未带 LF 的末行。
		const capacity = 64
		p = p[max(0, len(p)-capacity):]
		tail := h.tails[stream]
		h.tails[stream] = append(tail[max(0, len(tail)+len(p)-capacity):], p...)
	}
}

type protocolResult struct {
	text  string
	isErr bool
}

type commandProtocol struct {
	run, liveList, liveOutput, doneList, doneOutput protocolResult
	chunks                                          []string
	backgrounded, finished                          []int
}

func TestCommandByteObserverProtocolEquivalence(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		wantResult    string
		wantErr       bool
		wantTail      [2]string
	}{
		{"success", `printf 'alpha\nbeta\nlast'`, "[exit 0]\nalpha\nbeta\nlast", false, [2]string{"alpha\nbeta\nlast", ""}},
		{"nonzero", `printf 'out1\n'; printf 'err1\n' >&2; printf 'out2'; printf 'err2' >&2; exit 7`,
			"[exit 7]\nout1\nout2\n[stderr]\nerr1\nerr2", false, [2]string{"out1\nout2", "err1\nerr2"}},
		{"head-truncation", fmt.Sprintf(`printf 'head\n'; i=0; while [ "$i" -lt %d ]; do printf 'filler\n'; i=$((i+1)); done; printf 'tail-not-in-model'`, config.MaxToolLines+10),
			"[exit 0]\nhead\n", false, [2]string{"tail-not-in-model", ""}},
		{"cancel", `printf 'cancel-ready\n'; sleep 30`, "(命令已被用户中断)", true, [2]string{"cancel-ready\n", ""}},
		{"background", `printf 'live-out\n'; printf 'live-err\n' >&2; while [ ! -f release ]; do sleep 0.02; done; printf 'done-out'; printf 'done-err' >&2; exit 3`,
			"已转后台任务 #1", false, [2]string{"live-out\ndone-out", "live-err\ndone-err"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var baseline commandProtocol
			for _, mode := range []string{"absent", "unbound", "bound"} {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				h := &protocolHooks{}
				if tc.name == "cancel" {
					h.chunkReady = make(chan struct{})
					go func() {
						select {
						case <-h.chunkReady:
							cancel()
						case <-ctx.Done():
						}
					}()
				}
				observer := &protocolByteHooks{protocolHooks: h, testing: t, bind: mode == "bound"}
				var hooks CommandHooks = h
				if mode != "absent" {
					hooks = observer
				}
				timeout := 10 * time.Second
				if tc.name == "background" {
					timeout = 100 * time.Millisecond
				}
				runner := NewCommandRunner(WithCommandTimeout(timeout), WithCommandHooks(hooks))
				dir := t.TempDir()
				got := commandProtocol{}
				got.run.text, got.run.isErr = runner.NewTool(dir, allowAllGate()).Run(ctx, map[string]any{"command": tc.command})
				if tc.name == "cancel" {
					select {
					case <-h.chunkReady:
					default:
						t.Fatal("cancellation occurred before receiving command output")
					}
				}
				if tc.name == "background" {
					captureBackgroundProtocol(t, runner, h, dir, &got)
				}
				if !strings.HasPrefix(got.run.text, tc.wantResult) || got.run.isErr != tc.wantErr {
					t.Fatalf("%s: unexpected result %+v", mode, got.run)
				}
				if tc.name == "head-truncation" && strings.Contains(got.run.text, "tail-not-in-model") {
					t.Fatal("fixture did not trigger head truncation")
				}
				got.chunks, _, got.backgrounded, got.finished = h.snapshot()
				// 两条拷贝 goroutine 的回调全局先后不属于协议。
				slices.Sort(got.chunks)
				if mode == "absent" {
					baseline = got
				} else if observer.binds != 1 || !reflect.DeepEqual(got, baseline) {
					t.Fatalf("%s: protocol differs, binds=%d\n got %+v\nwant %+v", mode, observer.binds, got, baseline)
				}
				for i, want := range tc.wantTail {
					if mode != "bound" {
						if observer.bytes[i] != 0 {
							t.Errorf("%s: unbound stream %d received bytes", mode, i)
						}
					} else if !strings.HasSuffix(string(observer.tails[i]), want) || (want == "" && observer.bytes[i] != 0) {
						t.Errorf("stream %d: %d bytes, tail %q, want suffix %q", i, observer.bytes[i], observer.tails[i], want)
					}
				}
			}
		})
	}
}

func captureBackgroundProtocol(t *testing.T, r *CommandRunner, h *protocolHooks, dir string, result *commandProtocol) {
	t.Helper()
	release := filepath.Join(dir, "release")
	t.Cleanup(func() {
		if r.Background().Live() > 0 {
			_ = os.WriteFile(release, nil, 0o600)
			waitFor(t, 2*time.Second, func() bool { return r.Background().Live() == 0 })
		}
	})
	waitFor(t, 2*time.Second, func() bool {
		chunks, _, bgs, _ := h.snapshot()
		return len(chunks) == 2 && len(bgs) == 1
	})
	ctx := context.Background()
	list, output := r.NewListTool(), r.NewOutputTool()
	input := map[string]any{"id": 1}
	result.liveList.text, result.liveList.isErr = list.Run(ctx, nil)
	result.liveOutput.text, result.liveOutput.isErr = output.Run(ctx, input)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, func() bool {
		_, _, _, done := h.snapshot()
		return len(done) == 1
	})
	result.doneList.text, result.doneList.isErr = list.Run(ctx, nil)
	result.doneOutput.text, result.doneOutput.isErr = output.Run(ctx, input)
	if result.liveList.isErr || result.liveOutput.isErr || result.doneList.isErr || result.doneOutput.isErr ||
		!strings.Contains(result.liveList.text, "#1 [运行中]") ||
		!strings.Contains(result.liveOutput.text, "live-out") ||
		!strings.Contains(result.doneList.text, "#1 [已完成 exit 3]") ||
		!strings.HasSuffix(result.doneOutput.text, "live-out\ndone-out\n[stderr]\nlive-err\ndone-err") {
		t.Fatalf("background fixture did not exercise both states: %+v", result)
	}
}
