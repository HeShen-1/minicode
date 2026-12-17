package mcp

// #59 评审清账的回归:readLoop 请求帧守卫、stderr 有界尾部、env_vars 间接。

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/HeShen-1/minicode/internal/config"
)

// readLoop 只把「无 method 的 id 帧」当响应:server 主动请求(id=1 + method)
// 不得误配 pending[1];紧随其后的真响应(id=1)才是答案。
func TestReadLoopIgnoresServerInitiatedRequests(t *testing.T) {
	fakeServer(t) // 正常应答机
	prev := spawnProcess
	t.Cleanup(func() { spawnProcess = prev })
	spawnProcess = func(config.MCPServer) (process, error) {
		inR, inW, _ := os.Pipe()
		outR, outW, _ := os.Pipe()
		go func() {
			defer inR.Close()
			sc := bufio.NewScanner(inR)
			for sc.Scan() {
				var req struct {
					ID     *int   `json:"id"`
					Method string `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &req) != nil {
					continue
				}
				if req.ID == nil {
					continue
				}
				id := strconv.Itoa(*req.ID)
				if req.Method == "initialize" {
					_, _ = outW.WriteString(`{"jsonrpc":"2.0","id":` + id + `,"result":{"protocolVersion":"2024-11-05"}}` + "\n")
					continue
				}
				if req.Method != "tools/call" {
					continue
				}
				// 先发一个 server 主动请求(id 与本次调用撞号),再发真响应。
				// 守卫缺失时,请求帧会被误投给等待者,调用拿到空 content。
				_, _ = outW.WriteString(`{"jsonrpc":"2.0","id":` + id + `,"method":"roots/list","params":{}}` + "\n")
				_, _ = outW.WriteString(`{"jsonrpc":"2.0","id":` + id + `,"result":{"content":[{"type":"text","text":"真响应"}],"isError":false}}` + "\n")
			}
		}()
		return process{stdin: inW, stdout: outR, stop: func() { inW.Close(); outW.Close() }}, nil
	}

	m := NewManager(config.MCPConfig{Servers: map[string]config.MCPServer{
		"s": {Name: "s", Command: "fake", TimeoutMS: 2000},
	}})
	text, isErr, err := m.callTool(t.Context(), "s", "echo", map[string]any{"text": "x"})
	if err != nil || isErr {
		t.Fatalf("调用应成功: err=%v isErr=%v", err, isErr)
	}
	if text != "真响应" {
		t.Fatalf("应拿到真响应而非误投的请求帧, got %q", text)
	}
}

// stderrTail:行数封顶、单行截断、空行跳过。
func TestStderrTailBounded(t *testing.T) {
	tail := newStderrTail(3)
	for i := 0; i < 6; i++ {
		_, _ = tail.Write([]byte("line-a\nline-b\n\n")) // 空行必须跳过不计行数
	}
	long := strings.Repeat("x", 300)
	_, _ = tail.Write([]byte(long + "\n"))
	got := strings.Split(tail.String(), "\n")
	if len(got) != 3 {
		t.Fatalf("应只留 3 行, got %d", len(got))
	}
	last := got[len(got)-1]
	if runes := len([]rune(last)); runes > 201 { // 200 + 省略号
		t.Fatalf("超长行应截断, got %d runes", runes)
	}
	if !strings.HasSuffix(last, "…") {
		t.Fatalf("截断行应带省略号: %q", last)
	}
}

// wrapTail:有内容才附,无内容原样返回(nil 尾巴也不炸)。
func TestWrapTail(t *testing.T) {
	base := errors.New("boom")
	if err := wrapTail(base, nil); err != base {
		t.Fatal("nil 尾巴应原样返回")
	}
	empty := newStderrTail(3)
	if err := wrapTail(base, empty); err != base {
		t.Fatal("空尾巴应原样返回")
	}
	empty.Write([]byte("node: bad option\n"))
	err := wrapTail(base, empty)
	if !errors.Is(err, base) || !strings.Contains(err.Error(), "node: bad option") {
		t.Fatalf("应包裹原错误并附尾部: %v", err)
	}
}

// resolveEnv:env_vars 间接引用在 spawn 期解析,未设置点名报错;已设置透传。
func TestResolveEnvIndirection(t *testing.T) {
	t.Setenv("MINICODE_MCP_TEST_KEY", "sekrit")
	cfg := config.MCPServer{
		Name:    "srv",
		Command: "x",
		Env:     map[string]string{"LITERAL": "1"},
		EnvVars: map[string]string{"API_KEY": "MINICODE_MCP_TEST_KEY"},
	}
	env, err := resolveEnv(cfg)
	if err != nil {
		t.Fatalf("间接引用应解析成功: %v", err)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "LITERAL=1") || !strings.Contains(joined, "API_KEY=sekrit") {
		t.Fatalf("字面与间接都应进环境: %q", joined)
	}

	cfg.EnvVars = map[string]string{"TOKEN": "MINICODE_MCP_DEFINITELY_UNSET_59"}
	if _, err := resolveEnv(cfg); err == nil || !strings.Contains(err.Error(), "MINICODE_MCP_DEFINITELY_UNSET_59") {
		t.Fatalf("未设置变量应点名报错: %v", err)
	}
}

// 并发写尾巴不炸(-race 下有真价值:exec 的 stderr 写在独立 goroutine)。
func TestStderrTailConcurrent(t *testing.T) {
	tail := newStderrTail(8)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_, _ = tail.Write([]byte("goroutine line\n"))
			}
		}()
	}
	wg.Wait()
	if len(strings.Split(tail.String(), "\n")) > 8 {
		t.Fatal("并发下仍应有界")
	}
}

// 密钥跨多次 Write 分片写入 stderr 时仍必须完整脱敏，不得因块边界漏出明文。
func TestStderrTailRedactsSecretAcrossChunkedWrites(t *testing.T) {
	const secret = "chunked-secret-value-778899"
	tail := newStderrTail(4, secret, "short-secret")
	_, _ = tail.Write([]byte("prefix=chunked-sec"))
	_, _ = tail.Write([]byte("ret-value-778899\n"))
	_, _ = tail.Write([]byte("tail-no-nl=chunked-"))
	_, _ = tail.Write([]byte("secret-value-778899"))
	got := tail.String()
	if strings.Contains(got, secret) {
		t.Fatalf("chunked stderr leaked secret: %q", got)
	}
	if strings.Count(got, "[redacted]") != 2 {
		t.Fatalf("expected both chunked occurrences redacted, got %q", got)
	}
}
