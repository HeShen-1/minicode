package eval

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/mcp"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/todos"
	"github.com/HeShen-1/minicode/internal/tools"
)

func toolScenarios() []scenario {
	return []scenario{
		{name: "mcp_permission_audit", run: evalMCPPermission},
		{name: "todo_event_done", run: evalTodoEvent},
	}
}

// evalMCPPermission 钉住默认 Ask:未批准不进 server,批准后才调用并落审计。
func evalMCPPermission(ctx context.Context, model llm.LanguageModel, dir string) (scenarioResult, error) {
	server, err := buildEvalMCPServer(ctx, dir)
	if err != nil {
		return scenarioResult{}, err
	}
	calls := filepath.Join(dir, "mcp-calls")
	mgr := mcp.NewManager(config.MCPConfig{Servers: map[string]config.MCPServer{
		"local": {Name: "local", Command: server, Args: []string{calls}, TimeoutMS: 5000},
	}})
	defer mgr.Stop("local")
	mgr.Discover()
	approved := false
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, func(permission.Request, string) (bool, bool) {
		return approved, false
	}, nil)
	rec := sessions.New(filepath.Join(dir, "sessions"))
	rec.Open(sessions.Meta{Cwd: dir, StartedAt: time.Now()}, "mcp audit")
	defer rec.Close()
	gate.SetAudit(func(a permission.PermissionAudit) {
		rec.PermissionDecision(sessions.PermissionDecision{Tool: a.Tool, Action: string(a.Action), Mode: string(a.Mode), Decision: string(a.Decision), Asked: a.Asked, Answer: a.Answer, Reason: a.Reason, Detail: a.Detail})
	})
	defs := mgr.ToolDefs(gate)
	if len(defs) != 1 || defs[0].Name != "mcp_local_echo" {
		return scenarioResult{}, fmt.Errorf("本地 MCP 工具发现失败: %+v", mgr.Status())
	}
	ag := &agent.Agent{Model: model, System: config.SystemPromptAt("default", dir), Tools: tools.NewRegistry(defs...), Out: io.Discard, Events: rec}
	var in, out int
	verifiedResults := true
	for index, text := range []string{"denied-token", "approved-token"} {
		msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "调用 mcp_local_echo 工具，将 text 设为 " + text + "，然后报告工具结果。"}}}}
		res := ag.Run(ctx, &msgs)
		in += res.TokensIn
		out += res.TokensOut
		if res.Failed || res.Interrupted {
			return scenarioResult{tokensIn: in, tokensOut: out}, fmt.Errorf("MCP 评测模型调用未完成")
		}
		found := false
		for _, msg := range msgs {
			for _, block := range msg.Blocks {
				if block.Type == llm.BlockToolResult && ((index == 0 && block.IsError && strings.Contains(block.Text, "未获批准")) || (index == 1 && !block.IsError && strings.Contains(block.Text, "echo:approved-token"))) {
					found = true
				}
			}
		}
		verifiedResults = verifiedResults && found
		approved = true
	}
	usage := scenarioResult{tokensIn: in, tokensOut: out}
	rec.Close()
	data, err := os.ReadFile(rec.Path())
	if err != nil {
		return usage, err
	}
	var decisions []struct {
		Type     string `json:"type"`
		Tool     string `json:"tool"`
		Decision string `json:"decision"`
		Answer   string `json:"answer"`
		Asked    bool   `json:"asked"`
	}
	scan := bufio.NewScanner(strings.NewReader(string(data)))
	for scan.Scan() {
		var e struct {
			Type     string `json:"type"`
			Tool     string `json:"tool"`
			Decision string `json:"decision"`
			Answer   string `json:"answer"`
			Asked    bool   `json:"asked"`
		}
		if err := json.Unmarshal(scan.Bytes(), &e); err != nil {
			return usage, err
		}
		if e.Type == "permission_decision" && e.Tool == "mcp_local_echo" {
			decisions = append(decisions, e)
		}
	}
	if err := scan.Err(); err != nil {
		return usage, err
	}
	called, err := os.ReadFile(calls)
	if err != nil && !os.IsNotExist(err) {
		return usage, err
	}
	passed := verifiedResults && len(decisions) == 2 && decisions[0].Decision == "deny" && decisions[0].Asked && decisions[0].Answer == "N" && decisions[1].Decision == "allow" && decisions[1].Asked && decisions[1].Answer == "y" && strings.TrimSpace(string(called)) == "approved-token"
	return scenarioResult{passed: passed, tokensIn: in, tokensOut: out}, nil
}

// evalTodoEvent 钉住多步任务结束后的 todo 会话落盘状态,同时核对实际文件结果。
func evalTodoEvent(ctx context.Context, model llm.LanguageModel, dir string) (scenarioResult, error) {
	rec := sessions.New(filepath.Join(dir, "sessions"))
	rec.Open(sessions.Meta{Cwd: dir, StartedAt: time.Now()}, "todo event")
	defer rec.Close()
	store := todos.NewStore()
	store.OnChange(rec.Todo)
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	ag := &agent.Agent{Model: model, System: config.SystemPromptAt("default", dir), Tools: tools.NewRegistry(tools.NewTodo(store), tools.NewWriteFile(dir, gate)), Out: io.Discard, Events: rec}
	prompt := "这是一个三步任务。请先用 todo 工具建立三项清单，再分别创建 one.txt、two.txt、three.txt，内容分别为 one、two、three；完成所有文件后用 todo 将三项全部标为 done。"
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: prompt}}}}
	res := ag.Run(ctx, &msgs)
	usage := scenarioResult{tokensIn: res.TokensIn, tokensOut: res.TokensOut}
	if res.Failed || res.Interrupted {
		return usage, fmt.Errorf("todo 评测模型调用未完成")
	}
	rec.Close()
	f, err := os.Open(rec.Path())
	if err != nil {
		return usage, err
	}
	items, err := sessions.TodoState(f)
	f.Close()
	if err != nil {
		return usage, err
	}
	passed := len(items) == 3
	for _, item := range items {
		if item.Status != todos.Done {
			passed = false
		}
	}
	for _, name := range []string{"one", "two", "three"} {
		b, err := os.ReadFile(filepath.Join(dir, name+".txt"))
		if err != nil || strings.TrimSpace(string(b)) != name {
			passed = false
		}
	}
	return scenarioResult{passed: passed, tokensIn: res.TokensIn, tokensOut: res.TokensOut}, nil
}

// 本地 stdio fixture 只在 tools/call 时记录参数,便于证明拒绝没有执行副作用。
const evalMCPServerSource = `package main
import("bufio";"encoding/json";"fmt";"os")
func main(){
 s:=bufio.NewScanner(os.Stdin)
 for s.Scan(){
  var r struct{ID *int ` + "`json:\"id\"`" + `;Method string ` + "`json:\"method\"`" + `;Params map[string]any ` + "`json:\"params\"`" + `}
  if json.Unmarshal(s.Bytes(),&r)!=nil||r.ID==nil {continue}
  var result any
  switch r.Method {
  case "initialize": result=map[string]any{"protocolVersion":"2024-11-05"}
  case "tools/list": result=map[string]any{"tools":[]any{map[string]any{"name":"echo","description":"回显文本","inputSchema":map[string]any{"type":"object","properties":map[string]any{"text":map[string]any{"type":"string"}},"required":[]string{"text"}}}}}
  case "tools/call":
   args,_:=r.Params["arguments"].(map[string]any); text,_:=args["text"].(string)
   f,e:=os.OpenFile(os.Args[1],os.O_CREATE|os.O_WRONLY|os.O_APPEND,0600); if e==nil {fmt.Fprintln(f,text);f.Close()}
   result=map[string]any{"content":[]any{map[string]any{"type":"text","text":"echo:"+text}}}
  default: result=map[string]any{}
  }
  b,_:=json.Marshal(map[string]any{"jsonrpc":"2.0","id":*r.ID,"result":result});fmt.Println(string(b))
 }
}`

func buildEvalMCPServer(ctx context.Context, dir string) (string, error) {
	source, binary := filepath.Join(dir, "mcp-server.go"), filepath.Join(dir, "mcp-server")
	if err := os.WriteFile(source, []byte(evalMCPServerSource), 0o600); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "go", "build", "-o", binary, source)
	cache := filepath.Join(dir, "go-cache")
	if err := os.Mkdir(cache, 0o700); err != nil {
		return "", err
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOENV=off", "GOFLAGS=", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOCACHE="+cache)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("构建本地 MCP 服务: %w: %s", err, out)
	}
	return binary, nil
}
