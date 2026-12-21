// Package mcp 是最小 stdio MCP 客户端(#57):JSON-RPC 2.0 over stdin/stdout,
// initialize → tools/list → tools/call。server 是任意代码执行——默认全 Ask;
// [mcp].allow 白名单整 server 放行(配置即信任)。无配置零开销、零进程。
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/buildinfo"
	"github.com/HeShen-1/minicode/internal/config"
)

// ToolInfo 一个远端工具(来自 tools/list)。
type ToolInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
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

var errManagerClosed = errors.New("MCP manager closed")

// Server 单个 MCP server 的连接与状态。mu 只保护短临界区(状态/pending 查表),
// callMu 串行化「spawn + 单请求」——读循环回调能拿到 mu,不会被等待中的调用
// 堵死。callMu 同时是唯一 spawn 闸:Discover/Preheat/callTool 任何并发组合
// 都不会双 spawn(双 spawn 会重置 pending、孤儿化先前等待者并泄漏进程,
// 2026-11-20 #57 评审修复)。
type Server struct {
	name string
	cfg  config.MCPServer

	mu         sync.Mutex
	callMu     chan struct{}
	stopWG     sync.WaitGroup
	proc       process
	pending    map[int]chan rpcResponse
	nextID     int
	tools      []ToolInfo
	discovered bool
	closed     bool
	state      string // stopped|idle|ready|error
	lastErr    error
	gen        int // 进程代次:旧 readLoop 退出时不得清掉新进程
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

// Discover 兼容既有评测与测试的阻塞包装，内部转发到可取消版本。
func (m *Manager) Discover() {
	_ = m.DiscoverContext(context.Background())
}

// DiscoverContext 并行抓取每个 server 的工具清单，抓完即惰性停进程转入 idle；
// 全程尊重 ctx 取消，单服务失败只记录到该服务状态而不拖垮其余服务。
func (m *Manager) DiscoverContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	names := m.Names()
	if len(names) == 0 {
		return nil
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, name := range names {
		s := m.servers[name]
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.discover(ctx); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.Join(errs...)
}

// ReconnectContext 重连指定 server（name 为空时重连全部）：先停旧进程，再重新握手并刷新 tools/list，
// 成功后保持 ready 连接态；全程尊重 ctx 取消。
func (m *Manager) ReconnectContext(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var targets []*Server
	if name != "" {
		s, ok := m.servers[name]
		if !ok {
			return fmt.Errorf("unknown MCP server %q", name)
		}
		targets = []*Server{s}
	} else {
		for _, n := range m.Names() {
			targets = append(targets, m.servers[n])
		}
	}
	if len(targets) == 0 {
		return nil
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, srv := range targets {
		s := srv
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.reconnect(ctx); err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.Join(errs...)
}

// Close 终态关闭全部 server：先置 closed=true 阻断后续 spawn 并立刻摘除运行中进程，
// 再排空各 server 的在途 callMu（包含并发中的 spawnProcess），幂等且线程安全。
func (m *Manager) Close() {
	if m == nil {
		return
	}
	var wg sync.WaitGroup
	for _, s := range m.servers {
		srv := s
		wg.Add(1)
		go func() {
			defer wg.Done()
			srv.closeTerminal()
		}()
	}
	wg.Wait()
}

// HasServer 判断指定名称是否为已配置 MCP 服务。
func (m *Manager) HasServer(name string) bool {
	if m == nil {
		return false
	}
	_, ok := m.servers[name]
	return ok
}

// StopServer 按名停止单个服务（name 为空时可复用停止全部，不置终态 closed），
// 保留既有错误诊断或已发现状态供后续 /mcp reconnect 使用。
func (m *Manager) StopServer(name string) error {
	if m == nil {
		return errors.New("no MCP servers configured")
	}
	if name == "" {
		var wg sync.WaitGroup
		for _, s := range m.servers {
			srv := s
			wg.Add(1)
			go func() {
				defer wg.Done()
				srv.stop()
			}()
		}
		wg.Wait()
		return nil
	}
	s, ok := m.servers[name]
	if !ok {
		return fmt.Errorf("unknown MCP server %q", name)
	}
	s.stop()
	return nil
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
	Name       string
	State      string // stopped|idle|ready|error
	Discovered bool
	Allowed    bool
	Err        string
	Tools      []ToolInfo
}

func (m *Manager) Status() []Status {
	out := make([]Status, 0, len(m.servers))
	for _, name := range m.Names() {
		s := m.servers[name]
		s.mu.Lock()
		errMsg := redactSecrets(errText(s.lastErr), secretValues(s.cfg))
		out = append(out, Status{
			Name:       name,
			State:      s.state,
			Discovered: s.discovered,
			Allowed:    m.allowed(name),
			Err:        errMsg,
			Tools:      append([]ToolInfo(nil), s.tools...),
		})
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
		return "", true, s.redactErr(err)
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := s.callLocked(ctx, "tools/call", map[string]any{"name": tool, "arguments": args}, &res); err != nil {
		return "", true, s.redactErr(err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if c.Type == "text" || c.Type == "" {
			b.WriteString(c.Text)
		}
	}
	text := b.String()
	if res.IsError {
		text = redactSecrets(text, secretValues(s.cfg))
	}
	return text, res.IsError, nil
}

// ===== Server 生命周期 =====

func (s *Server) redactErr(err error) error {
	return redactError(err, secretValues(s.cfg))
}

func (s *Server) stoppedStateLocked() string {
	if s.discovered {
		return "idle"
	}
	return "stopped"
}

func (s *Server) discover(ctx context.Context) error {
	select {
	case s.callMu <- struct{}{}:
		defer func() { <-s.callMu }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := s.ensureLocked(ctx); err != nil {
		return err
	}
	if err := s.refreshToolsLocked(ctx); err != nil {
		return err
	}
	s.stopWithState("idle", true)
	return nil
}

func (s *Server) reconnect(ctx context.Context) error {
	select {
	case s.callMu <- struct{}{}:
		defer func() { <-s.callMu }()
	case <-ctx.Done():
		return ctx.Err()
	}
	s.stop()
	if err := s.ensureLocked(ctx); err != nil {
		return err
	}
	return s.refreshToolsLocked(ctx)
}

func (s *Server) refreshToolsLocked(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errManagerClosed
	}
	tail := s.proc.stderr
	s.mu.Unlock()
	var list struct {
		Tools []ToolInfo `json:"tools"`
	}
	if err := s.callLocked(ctx, "tools/list", map[string]any{}, &list); err != nil {
		if ctx.Err() != nil {
			s.stop()
			return ctx.Err()
		}
		err = s.redactErr(wrapTail(err, tail))
		s.mu.Lock()
		if s.closed {
			stopFn := s.detachProcLocked(s.stoppedStateLocked())
			s.mu.Unlock()
			if stopFn != nil {
				stopFn()
			}
			return errManagerClosed
		}
		s.lastErr = err
		stopFn := s.detachProcLocked("error")
		s.mu.Unlock()
		if stopFn != nil {
			stopFn()
		}
		return err
	}
	s.mu.Lock()
	if s.closed {
		stopFn := s.detachProcLocked(s.stoppedStateLocked())
		s.mu.Unlock()
		if stopFn != nil {
			stopFn()
		}
		return errManagerClosed
	}
	s.tools = list.Tools
	s.discovered = true
	s.lastErr = nil
	s.mu.Unlock()
	return nil
}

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
	if s.closed {
		s.mu.Unlock()
		return errManagerClosed
	}
	if s.state == "ready" && s.proc.stdin != nil {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	// spawn 与 initialize 都不持 mu:callLocked 内部要拿 mu 登记 pending。
	pr, err := spawnProcess(s.cfg)
	if err != nil {
		err = s.redactErr(err)
		s.mu.Lock()
		if !s.closed {
			s.lastErr = err
			s.state = "error"
		}
		s.mu.Unlock()
		return err
	}
	s.mu.Lock()
	if s.closed {
		stopFn := s.trackStopLocked(pr.stop)
		s.mu.Unlock()
		if stopFn != nil {
			stopFn()
		}
		return errManagerClosed
	}
	s.proc = pr
	s.pending = map[int]chan rpcResponse{}
	s.nextID = 1
	s.state = s.stoppedStateLocked()
	s.gen++
	gen := s.gen
	s.mu.Unlock()
	go s.readLoop(pr.stdout, gen)

	var init json.RawMessage
	if err := s.callLocked(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "minicode", "version": buildinfo.ShortVersion()},
	}, &init); err != nil {
		if ctx.Err() != nil {
			s.stop()
			return ctx.Err()
		}
		err = s.redactErr(wrapTail(err, pr.stderr)) // #59:附脱敏后的 stderr 尾部,配置错一眼可辨
		s.mu.Lock()
		if s.closed {
			stopFn := s.detachProcLocked(s.stoppedStateLocked())
			s.mu.Unlock()
			if stopFn != nil {
				stopFn()
			}
			return errManagerClosed
		}
		s.lastErr = err
		stopFn := s.detachProcLocked("error")
		s.mu.Unlock()
		if stopFn != nil {
			stopFn()
		}
		return err
	}
	s.mu.Lock()
	if s.closed {
		stopFn := s.detachProcLocked(s.stoppedStateLocked())
		s.mu.Unlock()
		if stopFn != nil {
			stopFn()
		}
		return errManagerClosed
	}
	s.state = "ready"
	s.lastErr = nil
	s.mu.Unlock()
	// MCP 规范:initialize 响应之后、任何其他请求之前,客户端必须发
	// notifications/initialized。放在 ensure 里而不是只在 Discover——
	// Discover 抓完清单即停进程,惰性重连的 tools/call 此前从未发过,
	// 严格实现的 server 会拒收未初始化的请求(#57 评审修复)。
	if err := s.callLocked(ctx, "notifications/initialized", map[string]any{}, nil); err != nil {
		if ctx.Err() != nil {
			s.stop()
			return ctx.Err()
		}
		err = s.redactErr(wrapTail(err, pr.stderr))
		s.mu.Lock()
		if s.closed {
			stopFn := s.detachProcLocked(s.stoppedStateLocked())
			s.mu.Unlock()
			if stopFn != nil {
				stopFn()
			}
			return errManagerClosed
		}
		s.lastErr = err
		stopFn := s.detachProcLocked("error")
		s.mu.Unlock()
		if stopFn != nil {
			stopFn()
		}
		return err
	}
	return nil
}

func (s *Server) closeTerminal() {
	s.mu.Lock()
	s.closed = true
	stopFn := s.detachProcLocked(s.stoppedStateLocked())
	s.mu.Unlock()
	if stopFn != nil {
		stopFn()
	}
	// 等待在途的 spawnProcess/RPC 退出 callMu，确保 Close 返回后再无新进程发布。
	s.callMu <- struct{}{}
	s.mu.Lock()
	stopFn = s.detachProcLocked(s.stoppedStateLocked())
	s.mu.Unlock()
	<-s.callMu
	if stopFn != nil {
		stopFn()
	}
	// 等待所有已脱锁执行中的 pr.stop()（如 readLoop / StopServer / 并发 Close）全部收尾。
	s.stopWG.Wait()
}

func (s *Server) stop() {
	s.stopWithState("", false)
}

func (s *Server) stopWithState(nextState string, clearErr bool) {
	s.mu.Lock()
	if clearErr {
		s.lastErr = nil
	}
	if nextState == "" {
		if s.lastErr != nil {
			nextState = "error"
		} else {
			nextState = s.stoppedStateLocked()
		}
	}
	stopFn := s.detachProcLocked(nextState)
	s.mu.Unlock()
	if stopFn != nil {
		stopFn()
	}
}

// trackStopLocked 在持 s.mu 时登记脱锁销毁句柄，保证 Close() 必等全部在途清理结束。
func (s *Server) trackStopLocked(fn func()) func() {
	if fn == nil {
		return nil
	}
	s.stopWG.Add(1)
	return func() {
		defer s.stopWG.Done()
		fn()
	}
}

func (s *Server) detachProcLocked(nextState string) func() {
	s.gen++
	stopFn := s.trackStopLocked(s.proc.stop)
	s.proc = process{}
	s.state = nextState
	for id, ch := range s.pending {
		ch <- rpcResponse{err: fmt.Errorf("MCP %s: server 已退出", s.name)}
		delete(s.pending, id)
	}
	return stopFn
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
			s.lastErr = s.redactErr(wrapTail(fmt.Errorf("MCP %s: %s 超时(%s)", s.name, method, timeout), tail))
			err := s.lastErr
			stopFn := s.detachProcLocked("error")
			s.mu.Unlock()
			if stopFn != nil {
				stopFn()
			}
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
	// 进程非预期退出（主动 stop 会在摘除时递增 gen，因此走到这里必为对端异常退出）：
	// 先摘除本代进程并调用 stopFn 回收子进程与刷净 stderr 管道，
	// 再记录 error 状态与脱敏诊断（保留 discovered/tools）并唤醒本代等待者。
	s.mu.Lock()
	if s.gen != gen {
		s.mu.Unlock()
		return
	}
	s.gen++
	exitGen := s.gen
	tail := s.proc.stderr
	stopFn := s.trackStopLocked(s.proc.stop)
	s.proc = process{}
	pending := s.pending
	s.pending = nil
	s.mu.Unlock()
	if stopFn != nil {
		stopFn()
	}
	msg := s.redactErr(wrapTail(fmt.Errorf("MCP %s: server 已退出", s.name), tail))
	s.mu.Lock()
	if s.gen == exitGen && !s.closed {
		s.lastErr = msg
		s.state = "error"
	}
	s.mu.Unlock()
	for _, ch := range pending {
		ch <- rpcResponse{err: msg}
	}
}
