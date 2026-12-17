package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/tools"
)

const (
	// stopGraceTimeout 给 MCP 子进程组 SIGTERM 的短暂优雅退出窗口，超时后升级 SIGKILL。
	stopGraceTimeout = 150 * time.Millisecond
	// stopKillTimeout 兜底限制 cmd.Wait 等待时长，防止异常内核态阻塞关闭流程。
	stopKillTimeout = 500 * time.Millisecond
	// stopStderrTimeout 兜底限制 stderr 读管道收尾时长，防止逃逸后代持管卡死关闭。
	stopStderrTimeout = 150 * time.Millisecond
	// maxStderrPartialBytes 封顶无换行超长 stderr 缓冲，避免话痨进程耗尽内存。
	maxStderrPartialBytes = 4096
)

// stderrTail 收 MCP server stderr 的有界尾部(#59 评审清账):连接失败/
// 超时的错误信息附上最后几行,配置写错(node 找不到、参数非法)才有的排障;
// 正常路径零展示。按真实换行组行，跨多次 Write 分片吐出的密钥也能完整脱敏。
type stderrTail struct {
	mu      sync.Mutex
	lines   []string
	partial string
	max     int
	secrets []string
}

func newStderrTail(maxLines int, secrets ...string) *stderrTail {
	return &stderrTail{max: maxLines, secrets: normalizeSecrets(secrets)}
}

// Write 实现 io.Writer;仅在遇到换行符时定稿整行，避免分片 Write 把密钥腰斩漏脱敏。
func (t *stderrTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.partial += string(p)
	for {
		idx := strings.IndexByte(t.partial, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(t.partial[:idx], "\r")
		t.partial = t.partial[idx+1:]
		t.appendLineLocked(line)
	}
	if len(t.partial) > maxStderrPartialBytes {
		t.partial = redactSecrets(t.partial, t.secrets)
		if len(t.partial) > maxStderrPartialBytes {
			t.partial = t.partial[len(t.partial)-maxStderrPartialBytes:]
		}
	}
	return len(p), nil
}

func (t *stderrTail) appendLineLocked(line string) {
	if line == "" {
		return
	}
	t.lines = append(t.lines, t.finalizeLineLocked(line))
	if len(t.lines) > t.max {
		t.lines = t.lines[len(t.lines)-t.max:]
	}
}

func (t *stderrTail) finalizeLineLocked(line string) string {
	clean := redactSecrets(line, t.secrets)
	if r := []rune(clean); len(r) > 200 {
		clean = string(r[:200]) + "…"
	}
	return clean
}

func (t *stderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(t.lines)+1)
	out = append(out, t.lines...)
	if tail := strings.TrimRight(t.partial, "\r"); tail != "" {
		out = append(out, t.finalizeLineLocked(tail))
		if len(out) > t.max {
			out = out[len(out)-t.max:]
		}
	}
	return redactSecrets(strings.Join(out, "\n"), t.secrets)
}

// normalizeSecrets 过滤空值并按长度降序排列，防止短子串先替换破坏长密钥的完整脱敏。
func normalizeSecrets(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func secretValues(cfg config.MCPServer) []string {
	if len(cfg.EnvVars) == 0 {
		return nil
	}
	vals := make([]string, 0, len(cfg.EnvVars))
	for _, envName := range cfg.EnvVars {
		if v := os.Getenv(envName); v != "" {
			vals = append(vals, v)
		}
	}
	return normalizeSecrets(vals)
}

func redactSecrets(text string, secrets []string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	out := text
	for _, s := range secrets {
		if s != "" {
			out = strings.ReplaceAll(out, s, "[redacted]")
		}
	}
	return out
}

func redactError(err error, secrets []string) error {
	if err == nil || len(secrets) == 0 {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	raw := err.Error()
	clean := redactSecrets(raw, secrets)
	if clean == raw {
		return err
	}
	return errors.New(clean)
}

// wrapTail 给连接期错误补 stderr 尾部(有内容才附且不重复追加),死因一眼可见。
func wrapTail(err error, tail *stderrTail) error {
	if err == nil || tail == nil {
		return err
	}
	if strings.Contains(err.Error(), "server stderr 尾部:") {
		return err
	}
	if txt := tail.String(); txt != "" {
		return fmt.Errorf("%w\nserver stderr 尾部:\n%s", err, txt)
	}
	return err
}

// process 是可替换的 server 进程出口(测试注入假 server)。
type process struct {
	stdin  io.WriteCloser
	stdout io.Reader
	stderr *stderrTail // 有界尾部,失败路径排障用(#59);测试假件可 nil
	stop   func()
}

// resolveEnv 合成子进程环境:最小环境 + env 字面值 + env_vars 间接引用
// (spawn 期解析,未设置点名报错)。抽成纯函数便于单测(#59)。
func resolveEnv(cfg config.MCPServer) ([]string, error) {
	env := tools.MinimalEnv()
	for k, v := range cfg.Env {
		env = append(env, k+"="+v)
	}
	for key, name := range cfg.EnvVars { // #59:间接引用——密钥只以变量名进配置
		val := os.Getenv(name)
		if val == "" {
			return nil, fmt.Errorf("mcp.%s.env_vars: 环境变量 %s 未设置(KEY %s)", cfg.Name, name, key)
		}
		env = append(env, key+"="+val)
	}
	return env, nil
}

// spawnProcess 真身:command + args，独立进程组隔离，stderr 经独立管道有界回收(#59)。
var spawnProcess = func(cfg config.MCPServer) (process, error) {
	env, err := resolveEnv(cfg)
	if err != nil {
		return process{}, err
	}
	secrets := secretValues(cfg)
	inR, inW, err := os.Pipe()
	if err != nil {
		return process{}, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return process{}, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return process{}, err
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Env = env
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = errW
	configureProcGroup(cmd)
	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		_ = errR.Close()
		_ = errW.Close()
		return process{}, redactError(err, secrets)
	}
	// 子进程继承管道端后立即在父进程关闭对端，避免 EOF 永远不触发。
	_ = inR.Close()
	_ = outW.Close()
	_ = errW.Close()

	tail := newStderrTail(8, secrets...)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(tail, errR)
	}()

	var stopOnce sync.Once
	return process{
		stdin: inW, stdout: outR, stderr: tail,
		stop: func() {
			stopOnce.Do(func() {
				_ = inW.Close()
				if cmd.Process != nil {
					// 先发 SIGTERM 优雅退出，按真实进程组存活状态等待宽限期（与 stderr EOF 解耦），
					// 宽限期后仍存活则在 cmd.Wait() 回收 leader 之前向整组发 SIGKILL：
					// 内核在 wait 之前保留 leader PID/PGID，既防止 PGID 复用误杀，
					// 也确保已关 stderr 且忽略 SIGTERM 的同组后代被彻底清理。
					_ = terminateProcGroup(cmd.Process)
					if waitProcGroupGrace(cmd.Process, stopGraceTimeout) {
						_ = killProcGroup(cmd.Process)
					}
					waitDone := make(chan struct{})
					go func() {
						_ = cmd.Wait()
						close(waitDone)
					}()
					select {
					case <-waitDone:
					case <-time.After(stopKillTimeout):
					}
				}
				// 给 stderr 读取协程有界收尾窗口，超时后主动关闭读端避免逃逸后代持管卡死。
				select {
				case <-stderrDone:
				case <-time.After(stopStderrTimeout):
				}
				_ = errR.Close()
				<-stderrDone
				_ = outR.Close()
			})
		},
	}, nil
}
