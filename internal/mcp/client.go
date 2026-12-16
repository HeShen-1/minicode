// Package mcp 是最小 stdio MCP 客户端(#57):JSON-RPC 2.0 over stdin/stdout,
// initialize → tools/list → tools/call。server 是任意代码执行——默认全 Ask;
// [mcp].allow 白名单整 server 放行(配置即信任)。无配置零开销、零进程。
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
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

// ToolInfo 一个远端工具(来自 tools/list)。
type ToolInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// stderrTail 收 MCP server stderr 的有界尾部(#59 评审清账):连接失败/
// 超时的错误信息附上最后几行,配置写错(node 找不到、参数非法)才有的排障;
// 正常路径零展示。行数与单行长度都封顶,话痨 server 也占不住内存。
type stderrTail struct {
	mu    sync.Mutex
	lines []string
	max   int
}

func newStderrTail(maxLines int) *stderrTail { return &stderrTail{max: maxLines} }

// Write 实现 io.Writer(exec.Cmd.Stderr 直挂);按行切段、空行跳过、超长截断。
func (t *stderrTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, seg := range strings.Split(string(p), "\n") {
		seg = strings.TrimRight(seg, "\r")
		if seg == "" {
			continue
		}
		if r := []rune(seg); len(r) > 200 {
			seg = string(r[:200]) + "…"
		}
		t.lines = append(t.lines, seg)
		if len(t.lines) > t.max {
			t.lines = t.lines[len(t.lines)-t.max:]
		}
	}
	return len(p), nil
}

func (t *stderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n")
}

// wrapTail 给连接期错误补 stderr 尾部(有内容才附),死因一眼可见。
func wrapTail(err error, tail *stderrTail) error {
	if tail == nil {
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

// spawnProcess 真身:command + args,stderr 收进有界尾部而不是丢弃(#59)。
var spawnProcess = func(cfg config.MCPServer) (process, error) {
	cmd := exec.Command(cfg.Command, cfg.Args...)
	env, err := resolveEnv(cfg)
	if err != nil {
		return process{}, err
	}
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return process{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return process{}, err
	}
	tail := newStderrTail(8)
	cmd.Stderr = tail
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return process{}, err
	}
	return process{
		stdin: stdin, stdout: stdout, stderr: tail,
		stop: func() {
			stdin.Close()
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
		},
	}, nil
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

type rpcResponse struct {
	result json.RawMessage
	err    error
}

// Server 单个 MCP server 的连接与状态。mu 只保护短临界区(状态/pending 查表),
// callMu 串行化「spawn + 单请求」——读循环回调能拿到 mu,不会被等待中的调用
// 堵死。callMu 同时是唯一 spawn 闸:Discover/Preheat/callTool 任何并发组合
// 都不会双 spawn(双 spawn 会重置 pending、孤儿化先前等待者并泄漏进程,
// 2026-11-20 #57 评审修复)。
type Server struct {
	name string
	cfg  config.MCPServer

	mu      sync.Mutex
	callMu  chan struct{}
	proc    process
	pending map[int]chan rpcResponse
	nextID  int
	tools   []ToolInfo
	state   string // stopped|ready|error
	lastErr error
	gen     int // 进程代次:旧 readLoop 退出时不得清掉新进程
}

// Manager 管理全部 server(无配置时空表,零开销)。
type Manager struct {
	servers map[string]*Server
	allow   map[string]bool
}

// NewManager 构造管理器;allow 是整 server 免问白名单。
func NewManager(cfg config.MCPConfig) *Manager {
	m := &Manager{servers: map[string]*Server{}, allow: map[string]bool{}}
	for _, name := range cfg.Allow {
		m.allow[name] = true
	}
	for name, srv := range cfg.Servers {
		m.servers[name] = &Server{callMu: make(chan struct{}, 1), name: name, cfg: srv, state: "stopped"}
	}
	return m
}

// Names 稳定排序的 server 名。
func (m *Manager) Names() []string {
	out := make([]string, 0, len(m.servers))
	for name := range m.servers {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Discover 启动时抓每个 server 的工具清单(用于 system prompt 的工具描述/schema),
// 抓完即停进程——真正调用时才 spawn(惰性)。失败只标记该 server,不影响会话。
// 各 server 并行发现(评审 #57 修复):串行时 N 个慢/挂的 server 把启动卡成
// N×timeout 的台阶;并行后阻塞上界收敛到单个 server 的 timeout_ms——嫌慢
// 调小该 server 的 timeout_ms 即可(配置即产品,不加第二颗旋钮)。单个
// server 内部仍经 ensure() 的 callMu 串行,与 /mcp 预热、agent 调用互斥。
func (m *Manager) Discover() {
	var wg sync.WaitGroup
	for _, name := range m.Names() {
		s := m.servers[name]
		wg.Add(1)
		go func() {
			defer wg.Done()
			// initialize 与 notifications/initialized 都在 ensure 里成对发出
			// (#57 评审修复:通知跟连接走,不跟调用方走)。
			s.callMu <- struct{}{}
			defer func() { <-s.callMu }()
			if err := s.ensureLocked(context.Background()); err != nil {
				return
			}
			var list struct {
				Tools []ToolInfo `json:"tools"`
			}
			if err := s.callLocked(context.Background(), "tools/list", map[string]any{}, &list); err == nil {
				s.mu.Lock()
				s.tools = list.Tools
				s.mu.Unlock()
			}
			s.stop()
		}()
	}
	wg.Wait()
}

// Tools 返回已发现工具(供 ToolDefs 用),拷贝防外部改动。
func (m *Manager) toolsOf(name string) []ToolInfo {
	s := m.servers[name]
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ToolInfo(nil), s.tools...)
}

func (m *Manager) allowed(name string) bool { return m.allow[name] }

// Status 一行状态 + 工具摘要(供 /mcp 与 /status)。
type Status struct {
	Name  string
	State string
	Err   string
	Tools []ToolInfo
}

func (m *Manager) Status() []Status {
	out := make([]Status, 0, len(m.servers))
	for _, name := range m.Names() {
		s := m.servers[name]
		s.mu.Lock()
		out = append(out, Status{Name: name, State: s.state, Err: errText(s.lastErr), Tools: append([]ToolInfo(nil), s.tools...)})
		s.mu.Unlock()
	}
	return out
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Preheat 预热(首次调用前主动连通);Stop 停掉连接(下次调用重连)。
func (m *Manager) Preheat(name string) string {
	s, ok := m.servers[name]
	if !ok {
		return "未知 MCP server: " + name
	}
	if err := s.ensure(); err != nil {
		return fmt.Sprintf("%s 连接失败: %v", name, err)
	}
	return fmt.Sprintf("%s 已预热(%d 个工具)", name, len(m.toolsOf(name)))
}

func (m *Manager) Stop(name string) string {
	s, ok := m.servers[name]
	if !ok {
		return "未知 MCP server: " + name
	}
	s.stop()
	return name + " 已停止,下次调用自动重连"
}

// callTool 调远端工具;超时/崩溃 → 明确错误,不拖垮会话。
func (m *Manager) callTool(ctx context.Context, name, tool string, args map[string]any) (string, bool, error) {
	s, ok := m.servers[name]
	if !ok {
		return "", true, fmt.Errorf("未知 MCP server %q", name)
	}
	select {
	case s.callMu <- struct{}{}:
		defer func() { <-s.callMu }()
	case <-ctx.Done():
		return "", true, ctx.Err()
	}
	if err := s.ensureLocked(ctx); err != nil { // 已持 callMu(调用全程串行),走无锁版
		return "", true, err
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := s.callLocked(ctx, "tools/call", map[string]any{"name": tool, "arguments": args}, &res); err != nil {
		return "", true, err
	}
	var b strings.Builder
	for _, c := range res.Content {
		if c.Type == "text" || c.Type == "" {
			b.WriteString(c.Text)
		}
	}
	return b.String(), res.IsError, nil
}

// ===== Server 生命周期 =====

// ensure 串行化的 spawn 入口:Discover(启动)/ Preheat(/mcp 面板)/ callTool
// (agent goroutine)都从这里进。callMu 保证同一时刻只有一次 spawn——评审
// #57 修复前 Preheat 与 callTool 可并发双 spawn:后到的 spawn 重置 pending,
// 先前的等待者被孤儿化干等到超时;先 spawn 的进程无人 stop,泄漏到主程序退出。
func (s *Server) ensure() error {
	s.callMu <- struct{}{}
	defer func() { <-s.callMu }()
	return s.ensureLocked(context.Background())
}

// ensureLocked spawn + initialize;调用方必须已持 callMu。
func (s *Server) ensureLocked(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	if s.state == "ready" && s.proc.stdin != nil {
		s.mu.Unlock()
		return nil
	}
	if s.lastErr != nil {
		err := s.lastErr // 报告一次,下次调用允许重连
		s.lastErr = nil
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()

	// spawn 与 initialize 都不持 mu:callLocked 内部要拿 mu 登记 pending。
	pr, err := spawnProcess(s.cfg)
	if err != nil {
		s.mu.Lock()
		s.lastErr = err
		s.mu.Unlock()
		return err
	}
	s.mu.Lock()
	s.proc = pr
	s.pending = map[int]chan rpcResponse{}
	s.nextID = 1
	s.state = "stopped"
	s.gen++
	gen := s.gen
	s.mu.Unlock()
	go s.readLoop(pr.stdout, gen)

	var init json.RawMessage
	if err := s.callLocked(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "minicode", "version": config.Version},
	}, &init); err != nil {
		err = wrapTail(err, pr.stderr) // #59:附 stderr 尾部,配置错一眼可辨
		s.stop()
		s.mu.Lock()
		if ctx.Err() == nil {
			s.lastErr = err
		}
		s.mu.Unlock()
		return err
	}
	s.mu.Lock()
	s.state = "ready"
	s.mu.Unlock()
	// MCP 规范:initialize 响应之后、任何其他请求之前,客户端必须发
	// notifications/initialized。放在 ensure 里而不是只在 Discover——
	// Discover 抓完清单即停进程,惰性重连的 tools/call 此前从未发过,
	// 严格实现的 server 会拒收未初始化的请求(#57 评审修复)。
	if err := s.callLocked(ctx, "notifications/initialized", map[string]any{}, nil); err != nil {
		s.stop()
		return err
	}
	return nil
}

func (s *Server) stop() {
	s.mu.Lock()
	s.stopLocked()
	s.mu.Unlock()
}

func (s *Server) stopLocked() {
	if s.proc.stop != nil {
		s.proc.stop()
	}
	s.proc = process{}
	s.state = "stopped"
	for id, ch := range s.pending {
		ch <- rpcResponse{err: fmt.Errorf("MCP %s: server 已退出", s.name)}
		delete(s.pending, id)
	}
}

// 调用及握手均支持取消，写管道也可能阻塞，等待时不能持有状态锁。
func (s *Server) callLocked(ctx context.Context, method string, params any, out any) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	if s.proc.stdin == nil {
		s.mu.Unlock()
		return fmt.Errorf("MCP %s: 连接未就绪", s.name)
	}
	frame := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	notify := method == "notifications/initialized"
	var ch chan rpcResponse
	if !notify {
		id := s.nextID
		s.nextID++
		ch = make(chan rpcResponse, 1)
		s.pending[id] = ch
		frame["id"] = id
	}
	stdin, tail := s.proc.stdin, s.proc.stderr
	s.mu.Unlock()
	req, err := json.Marshal(frame)
	if err != nil {
		s.stop()
		return err
	}
	timeout := time.Duration(s.cfg.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = time.Duration(config.DefaultMCPTimeoutMS) * time.Millisecond
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	written := make(chan error, 1)
	go func() {
		if ctx.Err() != nil {
			written <- ctx.Err()
			return
		}
		_, err := fmt.Fprintf(stdin, "%s\n", req)
		written <- err
	}()
	for {
		select {
		case err := <-written:
			if err != nil {
				s.stop()
				return fmt.Errorf("MCP %s: 写请求失败: %w", s.name, err)
			}
			if notify {
				return nil
			}
		case <-ctx.Done():
			s.stop()
			return ctx.Err()
		case r := <-ch:
			if r.err != nil {
				return r.err
			}
			if out != nil && len(r.result) > 0 && string(r.result) != "null" {
				return json.Unmarshal(r.result, out)
			}
			return nil
		case <-timer.C:
			s.mu.Lock()
			s.stopLocked()
			s.lastErr = wrapTail(fmt.Errorf("MCP %s: %s 超时(%s)", s.name, method, timeout), tail)
			err := s.lastErr
			s.mu.Unlock()
			return err
		}
	}
}

func (s *Server) readLoop(r io.Reader, gen int) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var raw struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *rpcError       `json:"error"`
		}
		// 带 method 的帧是 server 主动发起的请求/通知,不是对我们的响应——
		// 纵深守卫(#59):若只看 id,一个 server 请求(id=1)会误配到并发等待
		// 中 pending[1] 的调用,把请求体当响应误投。capabilities:{} 已让合规
		// server 不发起调用,这里再兜一层。请求被忽略(不回包),对端自会超时。
		if json.Unmarshal(sc.Bytes(), &raw) != nil || raw.ID == nil || raw.Method != "" {
			continue
		}
		s.mu.Lock()
		var ch chan rpcResponse
		if s.gen == gen {
			ch = s.pending[*raw.ID]
			delete(s.pending, *raw.ID)
		}
		s.mu.Unlock()
		if ch == nil {
			continue
		}
		var resp rpcResponse
		if raw.Error != nil {
			resp.err = fmt.Errorf("MCP %s: %s(code %d)", s.name, raw.Error.Message, raw.Error.Code)
		} else {
			resp.result = raw.Result
		}
		ch <- resp
	}
	// 进程退出:唤醒本代等待者,清连接(旧代绝不动新代的 pending);
	// 自然死亡时附 stderr 尾部——server 自己打印的死因最有排障价值(#59)。
	s.mu.Lock()
	if s.gen == gen {
		msg := fmt.Errorf("MCP %s: server 已退出", s.name)
		msg = wrapTail(msg, s.proc.stderr)
		for id, ch := range s.pending {
			ch <- rpcResponse{err: msg}
			delete(s.pending, id)
		}
		s.proc = process{}
		s.state = "stopped"
	}
	s.mu.Unlock()
}
