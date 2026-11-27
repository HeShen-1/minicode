package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

// ===== 测试脚手架 =====

// fakeModel 脚本化子代理的模型:记录每次 Generate 收到的 system/tools/messages,
// 按剧本回放 Result;剧本耗尽后回放默认文本(防测试写一堆占位轮)。
type fakeModel struct {
	mu        sync.Mutex
	results   []llm.Result
	systems   []string
	messages  [][]llm.Message
	toolNames [][]string
}

func (m *fakeModel) Generate(_ context.Context, system string, infos []llm.ToolInfo, msgs []llm.Message, _ map[string]any) (llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.systems = append(m.systems, system)
	names := make([]string, 0, len(infos))
	for _, ti := range infos {
		names = append(names, ti.Name)
	}
	m.toolNames = append(m.toolNames, names)
	cp := make([]llm.Message, len(msgs))
	copy(cp, msgs)
	m.messages = append(m.messages, cp)
	if len(m.results) > 0 {
		r := m.results[0]
		m.results = m.results[1:]
		return r, nil
	}
	return llm.Result{Text: "默认报告"}, nil
}

func (m *fakeModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("fakeModel 不支持流式")
}

// echoTool 工厂里放一个最小工具:子代理的 Toolset 在测试里用工厂注入。
func echoTool() tools.Tool {
	return tools.Tool{
		Name: "echo",
		Run:  func(context.Context, map[string]any) (string, bool) { return "echo-out", false },
	}
}

func testDeps(model llm.LanguageModel) Deps {
	return Deps{
		Base:          "/tmp/fake-base",
		Mode:          permission.ModeYolo, // 测试免确认
		Toolset:       func(*permission.Gate) []tools.Tool { return []tools.Tool{echoTool()} },
		MainModel:     model,
		MainModelName: "test-model",
	}
}

func runTask(t *testing.T, deps Deps, input map[string]any) (string, bool) {
	t.Helper()
	tool := NewTool(deps)
	return tool.Run(context.Background(), input)
}

// ===== 行为测试 =====

// 端到端(#22 验收 1):派生 → 阻塞 → 子代理最终报告作为 tool_result 回传。
func TestTaskReturnsChildReportAsToolResult(t *testing.T) {
	model := &fakeModel{results: []llm.Result{{Text: "结论: 完成。"}}}
	out, isErr := runTask(t, testDeps(model), map[string]any{"prompt": "调查 foo.go 的圈复杂度"})
	if isErr {
		t.Fatalf("happy path must not be an error, got %q", out)
	}
	if out != "结论: 完成。" {
		t.Fatalf("report must pass through verbatim, got %q", out)
	}
}

// 隔离(#22 验收 2):子代理全新 messages——prompt 是唯一初始消息,
// 主历史绝不出现;system 是子代理专用的精简提示。
func TestTaskChildContextIsolated(t *testing.T) {
	model := &fakeModel{}
	deps := testDeps(model)
	deps.Base = "/work/project"
	out, isErr := runTask(t, deps, map[string]any{"prompt": "子任务背景: 父级机密内容 12345"})
	if isErr {
		t.Fatalf("got error: %q", out)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.messages) == 0 {
		t.Fatal("child model was never called")
	}
	first := model.messages[0]
	if len(first) != 1 || first[0].Role != "user" {
		t.Fatalf("child must start with exactly one user message, got %+v", first)
	}
	if got := first[0].Blocks[0].Text; got != "子任务背景: 父级机密内容 12345" {
		t.Fatalf("prompt must reach child verbatim, got %q", got)
	}
	if sys := model.systems[0]; !strings.Contains(sys, "子代理") || !strings.Contains(sys, "/work/project") {
		t.Fatalf("child system prompt must be task-specific and name the base dir, got %q", sys)
	}
}

// 报告 ≤500 字(#22 验收 3 的前半):超限硬截断并带标记;恰好 500 字原样通过。
func TestTaskTruncatesOverlongReport(t *testing.T) {
	long := strings.Repeat("报", 600)
	out, isErr := runTask(t, testDeps(&fakeModel{results: []llm.Result{{Text: long}}}),
		map[string]any{"prompt": "干"})
	if isErr || !strings.HasSuffix(out, "[报告超限截断]") {
		t.Fatalf("overlong report must be truncated with a marker, got isErr=%v out=%q", isErr, out)
	}
	if got := len([]rune(strings.TrimSuffix(out, "\n[报告超限截断]"))); got != 500 {
		t.Fatalf("truncated report must keep exactly 500 runes, got %d", got)
	}

	exact := strings.Repeat("好", 500)
	out2, _ := runTask(t, testDeps(&fakeModel{results: []llm.Result{{Text: exact}}}),
		map[string]any{"prompt": "干"})
	if out2 != exact {
		t.Fatalf("500-rune report must pass through untouched, got %d runes", len([]rune(out2)))
	}
}

// 缺 prompt 参数:显式报错(is_error),绝不拿空任务派生子代理。
func TestTaskMissingPromptIsError(t *testing.T) {
	out, isErr := runTask(t, testDeps(&fakeModel{}), map[string]any{})
	if !isErr || !strings.Contains(out, "prompt") {
		t.Fatalf("missing prompt must be an error naming the param, got %q (%v)", out, isErr)
	}
}

// 禁止嵌套 spawn(#22):子代理工具集里没有 task,子模型调 task 收到未知工具错误。
func TestTaskChildCannotSpawnNested(t *testing.T) {
	model := &fakeModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "t1", Name: "task", Input: map[string]any{"prompt": "嵌套派生"}}}},
		{ToolCalls: []llm.ToolCall{{ID: "e1", Name: "echo", Input: map[string]any{}}}},
		{Text: "done"},
	}}
	out, isErr := runTask(t, testDeps(model), map[string]any{"prompt": "外层任务"})
	if isErr || out != "done" {
		t.Fatalf("child must survive a nested-spawn attempt, got %q isErr=%v", out, isErr)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	var taskResult *llm.Block
	for _, b := range model.messages[1][2].Blocks {
		if b.Type == llm.BlockToolResult && b.ID == "t1" {
			bc := b
			taskResult = &bc
		}
	}
	if taskResult == nil {
		t.Fatalf("task tool_result missing from child history: %+v", model.messages[1])
	}
	if !taskResult.IsError || !strings.Contains(taskResult.Text, "未知工具 task") {
		t.Fatalf("nested spawn must be rejected as unknown tool, got %+v", taskResult)
	}
}

// 纵深防御:工厂误配了 task 工具也照样剔除,嵌套禁令不靠工厂自觉。
func TestTaskStripsTaskEvenIfFactoryMisconfigured(t *testing.T) {
	deps := testDeps(&fakeModel{})
	deps.Toolset = func(*permission.Gate) []tools.Tool {
		return []tools.Tool{echoTool(), NewTool(deps)} // 故意把 task 塞回工厂
	}
	model := deps.MainModel.(*fakeModel)
	model.results = []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "t1", Name: "task", Input: map[string]any{"prompt": "x"}}}},
		{Text: "done"},
	}
	out, isErr := runTask(t, deps, map[string]any{"prompt": "外层"})
	if isErr || out != "done" {
		t.Fatalf("child must survive misconfigured factory, got %q isErr=%v", out, isErr)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	b := model.messages[1][2].Blocks[0]
	if b.Text == "" || !strings.Contains(b.Text, "未知工具 task") {
		t.Fatalf("stripped task must yield unknown-tool result, got %+v", b)
	}
}

// alwaysToolModel 每轮都调工具:钉死 maxTurns=15 停止。
type alwaysToolModel struct{ calls int }

func (m *alwaysToolModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, _ []llm.Message, _ map[string]any) (llm.Result, error) {
	m.calls++
	// 入参随轮次变化:本测试验证的是收尾轮,不是死循环——同样的入参重复 5 轮
	// 会先被 #61 的重复工具调用检测拦下。
	return llm.Result{ToolCalls: []llm.ToolCall{
		{ID: fmt.Sprintf("c%d", m.calls), Name: "echo", Input: map[string]any{"step": m.calls}},
	}}, nil
}

func (m *alwaysToolModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("alwaysToolModel 不支持流式")
}

// 15 轮上限(#22):子代理永不收敛时,第 15 次 Generate 是收尾轮,之后强制停止。
// 收尾报告由 harness 点名上限(is_error=false:部分结果也是结果);
// 模型在收尾轮仍只回工具调用时,报告是兜底文案。
func TestTaskChildStopsAtMaxTurns(t *testing.T) {
	model := &alwaysToolModel{}
	out, isErr := runTask(t, testDeps(model), map[string]any{"prompt": "永不收敛的任务"})
	if isErr {
		t.Fatalf("turn-limit stop is a report, not an error, got %q", out)
	}
	if model.calls != ChildMaxTurns {
		t.Fatalf("child must stop after %d Generate calls, got %d", ChildMaxTurns, model.calls)
	}
	want := "[子代理已达到 15 轮上限并收尾,任务可能未完成]\n(已达轮数上限,模型未给出收尾总结)"
	if out != want {
		t.Fatalf("report must explain the turn-limit stop, got %q", out)
	}
}

// 收尾轮(学 OpenCode max-steps):第 15 次调用不带工具,模型写总结;
// 主模型收到的是「上限点名 + 真正的部分结果」,而不是一句状态文案。
func TestTaskChildSummarizesAtTurnLimit(t *testing.T) {
	const summary = "结论:查到了一半。未完成:foo.go 的调用方。建议:主代理直接读 foo.go。"
	var results []llm.Result
	for i := 1; i < ChildMaxTurns; i++ {
		// 入参逐轮变化:避开 #61 的重复工具调用检测,本测试只验证收尾轮
		results = append(results, llm.Result{ToolCalls: []llm.ToolCall{{ID: fmt.Sprintf("c%d", i), Name: "echo", Input: map[string]any{"step": i}}}})
	}
	results = append(results, llm.Result{Text: summary})
	model := &fakeModel{results: results}
	out, isErr := runTask(t, testDeps(model), map[string]any{"prompt": "很久的杂活"})
	if isErr {
		t.Fatalf("turn-limit landing is a report, not an error, got %q", out)
	}
	if want := "[子代理已达到 15 轮上限并收尾,任务可能未完成]\n" + summary; out != want {
		t.Fatalf("report must be the flagged summary, got %q", out)
	}
	if len(model.toolNames) != ChildMaxTurns {
		t.Fatalf("child must make exactly %d calls, got %d", ChildMaxTurns, len(model.toolNames))
	}
	for i, names := range model.toolNames {
		want := 1
		if i == ChildMaxTurns-1 {
			want = 0 // 最后一次是收尾轮:工具清单必须为空,模型只能写文字
		}
		if len(names) != want {
			t.Fatalf("call %d: got tools %v, want %d", i+1, names, want)
		}
	}
}

// #61:子代理走同一 loop——同一调用重复到阈值即停止,报告如实点名,不算错误。
func TestTaskChildReportsLoopDetection(t *testing.T) {
	var results []llm.Result
	for i := 0; i < agent.LoopThreshold+3; i++ {
		results = append(results, llm.Result{ToolCalls: []llm.ToolCall{{ID: fmt.Sprintf("c%d", i), Name: "echo", Input: map[string]any{"x": 1}}}})
	}
	model := &fakeModel{results: results}
	out, isErr := runTask(t, testDeps(model), map[string]any{"prompt": "原地打转"})
	if isErr {
		t.Fatalf("loop detection is a report, not an error, got %q", out)
	}
	if want := "[子代理检测到重复的工具调用,已停止,任务可能未完成]\n" + agent.LoopDetectedAnswer(); out != want {
		t.Fatalf("report must be flagged, got %q", out)
	}
	if len(model.toolNames) != agent.LoopThreshold {
		t.Fatalf("child must stop at the threshold, made %d calls", len(model.toolNames))
	}
}

// gateModel 节拍器模型:进场打一次点,然后等一个放行令牌才返回。
// 并发测试用它精确控制每个子代理停在 Generate 哪一步。
type gateModel struct {
	mu      sync.Mutex
	entered chan struct{}
	release chan struct{}
}

func (m *gateModel) Generate(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (llm.Result, error) {
	m.mu.Lock()
	entered, release := m.entered, m.release
	m.mu.Unlock()
	entered <- struct{}{}
	<-release
	return llm.Result{Text: "并发报告"}, nil
}

func (m *gateModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("gateModel 不支持流式")
}

// 并发上限 3(#22):3 个 task 同时跑,第 4 个阻塞等位;腾出名额立即放行。
func TestTaskConcurrencyCapBlocksFourth(t *testing.T) {
	m := &gateModel{entered: make(chan struct{}), release: make(chan struct{})}
	tool := NewTool(testDeps(m))
	input := map[string]any{"prompt": "并发"}
	results := make([]string, 4)
	errs := make([]bool, 4)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = tool.Run(context.Background(), input)
		}(i)
	}
	for i := 0; i < 3; i++ {
		<-m.entered // 前 3 个进闸并停在 Generate
	}
	select {
	case <-m.entered:
		t.Fatal("4th task must be blocked by the concurrency cap")
	case <-time.After(100 * time.Millisecond):
	}
	m.release <- struct{}{} // 腾一个名额 → 第 4 个立即进闸
	select {
	case <-m.entered:
	case <-time.After(time.Second):
		t.Fatal("4th task must proceed once a slot frees")
	}
	for i := 0; i < 3; i++ {
		m.release <- struct{}{}
	}
	wg.Wait()
	for i, e := range errs {
		if e {
			t.Fatalf("task %d must succeed, got %q", i, results[i])
		}
	}
}

// 排队等位可打断(#22:阻塞但 ctx 感知):4 号在闸外被取消 → 立即回 is_error,
// 已进闸的 3 个不受影响。
func TestTaskConcurrencyWaitCancelable(t *testing.T) {
	m := &gateModel{entered: make(chan struct{}), release: make(chan struct{})}
	tool := NewTool(testDeps(m))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	input := map[string]any{"prompt": "并发"}
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tool.Run(context.Background(), input)
		}()
	}
	for i := 0; i < 3; i++ {
		<-m.entered
	}
	blocked := make(chan string, 1)
	go func() {
		out, _ := tool.Run(ctx, map[string]any{"prompt": "排队中"})
		blocked <- out
	}()
	cancel() // 4 号还在闸外排队 → 立即返回错误
	select {
	case out := <-blocked:
		if !strings.Contains(out, "取消") {
			t.Fatalf("blocked task must report cancellation, got %q", out)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked task must return promptly on ctx cancel")
	}
	for i := 0; i < 3; i++ {
		m.release <- struct{}{}
	}
	wg.Wait()
}

// ===== 失败 / 血缘 / 路由 =====

// errModel 恒报错的子模型:模拟 provider 宕机。
type errModel struct{ err error }

func (m *errModel) Generate(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (llm.Result, error) {
	return llm.Result{}, m.err
}

func (m *errModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("errModel 不支持流式")
}

// 子代理模型失败 → is_error 回传主循环(#22 验收 4),报告带失败原因。
func TestTaskChildModelErrorIsError(t *testing.T) {
	out, isErr := runTask(t, testDeps(&errModel{err: fmt.Errorf("provider down")}),
		map[string]any{"prompt": "干"})
	if !isErr {
		t.Fatalf("child model failure must be is_error, got %q", out)
	}
	if !strings.Contains(out, "provider down") {
		t.Fatalf("error text must carry the reason, got %q", out)
	}
}

// 血缘(#22 验收 2):子会话 JSONL 第一行 session_meta 带 parent_session_id,
// 并记录完整过程(首条 user=prompt,末条 assistant=报告)。
func TestTaskChildSessionRecordsParentID(t *testing.T) {
	root := t.TempDir()
	deps := testDeps(&fakeModel{results: []llm.Result{{Text: "结论: 完成"}}})
	deps.SessionsRoot = root
	deps.ParentID = func() string { return "parent-abc" }
	out, isErr := runTask(t, deps, map[string]any{"prompt": "子任务:盘点依赖"})
	if isErr {
		t.Fatalf("got %q", out)
	}
	files, err := filepath.Glob(filepath.Join(root, "*", "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("want exactly 1 child session file, got %v (%v)", files, err)
	}
	lines := readJSONL(t, files[0])
	if lines[0]["type"] != "session_meta" {
		t.Fatalf("first event must be session_meta, got %v", lines[0]["type"])
	}
	if lines[0]["parent_session_id"] != "parent-abc" {
		t.Fatalf("child file must carry parent_session_id, got %v", lines[0])
	}
	if lines[0]["model"] != "test-model" {
		t.Fatalf("child meta must record the child model, got %v", lines[0])
	}
	// 完整过程:首条 message = prompt,末条 message = 报告
	var firstText, lastText string
	for _, l := range lines {
		if l["type"] != "message" {
			continue
		}
		msg := l["message"].(map[string]any)
		blocks := msg["blocks"].([]any)
		if len(blocks) == 0 {
			continue
		}
		b, _ := blocks[0].(map[string]any)
		if txt, ok := b["text"].(string); ok && txt != "" {
			if firstText == "" {
				firstText = txt
			}
			lastText = txt
		}
	}
	if firstText != "子任务:盘点依赖" {
		t.Fatalf("child transcript must open with the prompt, got %q", firstText)
	}
	if lastText != "结论: 完成" {
		t.Fatalf("child transcript must close with the report, got %q", lastText)
	}
}

// readJSONL 读一整个会话事件流(测试辅助)。
func readJSONL(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line is not valid JSON: %v", err)
		}
		out = append(out, m)
	}
	return out
}

// 模型路由:task 的 model 参数选 provider。"default" → 主模型(恒可解析);
// 未知名字 → is_error 并点名;半残配置 → is_error 点名环境变量。
func TestTaskModelRouting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MINI_AGENT_DIR", dir)
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".minicode.toml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// "default" → 主模型(fake 被子代理用上:system 记录非空即证)
	model := &fakeModel{}
	deps := testDeps(model)
	deps.SessionsRoot = t.TempDir()
	if _, isErr := runTask(t, deps, map[string]any{"prompt": "干", "model": "default"}); isErr {
		t.Fatal("model=default must route to the main model")
	}
	model.mu.Lock()
	if len(model.systems) == 0 {
		t.Fatal("main model must serve model=default children")
	}
	model.mu.Unlock()

	// 未知名字 → is_error 点名
	out, isErr := runTask(t, testDeps(&fakeModel{}), map[string]any{"prompt": "干", "model": "ghost"})
	if !isErr || !strings.Contains(out, "ghost") {
		t.Fatalf("unknown provider must error naming it, got %q (%v)", out, isErr)
	}

	// 半残配置(openai-compat 缺 env)→ is_error 点名环境变量
	write(`
[provider.halfbaked]
protocol = "openai-compat"
base_url_env = "TASK_TEST_MISSING_URL"
`)
	out, isErr = runTask(t, testDeps(&fakeModel{}), map[string]any{"prompt": "干", "model": "halfbaked"})
	if !isErr || !strings.Contains(out, "TASK_TEST_MISSING_URL") {
		t.Fatalf("half-configured provider must error naming the env, got %q (%v)", out, isErr)
	}
}

// scriptedModel 独立脚本模型(父代理用):严格按剧本回放,无默认回退。
type scriptedModel struct{ results []llm.Result }

func (m *scriptedModel) Generate(_ context.Context, _ string, _ []llm.ToolInfo, msgs []llm.Message, _ map[string]any) (llm.Result, error) {
	r := m.results[0]
	m.results = m.results[1:]
	_ = msgs
	return r, nil
}

func (m *scriptedModel) GenerateStream(context.Context, string, []llm.ToolInfo, []llm.Message, map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return nil, errors.New("scriptedModel 不支持流式")
}

// Ask 冒泡(#22 验收 3):子代理触发 Ask 时走共享问询端(主 REPL 的确认行),
// 而不是被子代理静默放行——确认门不因派生旁路。
func TestTaskChildAskBubblesToSharedAsker(t *testing.T) {
	model := &fakeModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "flaky", Input: map[string]any{}}}},
		{Text: "done"},
	}}
	deps := testDeps(model)
	deps.Mode = permission.ModeDefault // default 档:命令类逐条问
	var asked []string
	deps.AskForGate = func(func() permission.Mode) permission.AskFunc {
		return func(req permission.Request, _ string) (bool, bool) {
			asked = append(asked, req.Tool)
			return true, false
		}
	}
	deps.Toolset = func(gate *permission.Gate) []tools.Tool {
		return []tools.Tool{{
			Name:   "flaky",
			Action: permission.ActionExecute,
			Run: func(_ context.Context, _ map[string]any) (string, bool) {
				req := permission.Request{Tool: "flaky", Action: permission.ActionExecute}
				d, reason := gate.Check(req)
				switch {
				case d == permission.Deny:
					return "错误: 权限拒绝: " + reason, true
				case d == permission.Ask && !gate.Prompt(req, reason):
					return "用户拒绝", false
				}
				return "ran", false
			},
		}}
	}
	out, isErr := runTask(t, deps, map[string]any{"prompt": "x"})
	if isErr || out != "done" {
		t.Fatalf("child must complete after bubbling ask, got %q isErr=%v", out, isErr)
	}
	if len(asked) != 1 || asked[0] != "flaky" {
		t.Fatalf("child ask must reach the shared asker exactly once, got %v", asked)
	}
}

// 子门权限审计(#28):子代理的权限判定终局落进子会话事件流——子代理批了什么、
// 拒了什么与主会话分开成档,与 Ask 冒泡同走子门。
func TestTaskChildPermissionAuditLandsInChildTranscript(t *testing.T) {
	model := &fakeModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "flaky", Input: map[string]any{}}}},
		{Text: "done"},
	}}
	deps := testDeps(model)
	deps.Mode = permission.ModeDefault // default 档:命令类逐条问
	deps.SessionsRoot = t.TempDir()
	deps.ParentID = func() string { return "parent-abc" }
	deps.AskForGate = func(func() permission.Mode) permission.AskFunc {
		return func(permission.Request, string) (bool, bool) { return true, false } // 答 y
	}
	deps.Toolset = func(gate *permission.Gate) []tools.Tool {
		return []tools.Tool{{
			Name:   "flaky",
			Action: permission.ActionExecute,
			Run: func(_ context.Context, _ map[string]any) (string, bool) {
				req := permission.Request{Tool: "flaky", Action: permission.ActionExecute}
				d, reason := gate.Check(req)
				switch {
				case d == permission.Deny:
					return "错误: 权限拒绝: " + reason, true
				case d == permission.Ask && !gate.Prompt(req, reason):
					return "用户拒绝", false
				}
				return "ran", false
			},
		}}
	}
	out, isErr := runTask(t, deps, map[string]any{"prompt": "x"})
	if isErr || out != "done" {
		t.Fatalf("child must complete after bubbling ask, got %q isErr=%v", out, isErr)
	}
	files, err := filepath.Glob(filepath.Join(deps.SessionsRoot, "*", "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("want exactly 1 child session file, got %v (%v)", files, err)
	}
	var auditLines []map[string]any
	for _, l := range readJSONL(t, files[0]) {
		if l["type"] == "permission_decision" {
			auditLines = append(auditLines, l)
		}
	}
	if len(auditLines) != 1 {
		t.Fatalf("child transcript must carry exactly 1 permission_decision line, got %d: %v", len(auditLines), auditLines)
	}
	ev := auditLines[0]
	if ev["tool"] != "flaky" || ev["decision"] != "allow" || ev["asked"] != true || ev["answer"] != "y" {
		t.Fatalf("child audit line lost the outcome: %v", ev)
	}
}

// 主循环集成(#22 验收 4):task 回 is_error 后,主代理把失败当输入继续下一轮。
func TestTaskParentLoopContinuesAfterChildFailure(t *testing.T) {
	parentModel := &scriptedModel{results: []llm.Result{
		{ToolCalls: []llm.ToolCall{{ID: "p1", Name: "task", Input: map[string]any{"prompt": "派活"}}}},
		{Text: "继续"},
	}}
	deps := testDeps(&errModel{err: fmt.Errorf("boom")})
	deps.Base = t.TempDir()
	reg := tools.NewRegistry(NewTool(deps))
	ag := &agent.Agent{Model: parentModel, Tools: reg, Out: io.Discard}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "主任务"}}}}
	res := ag.Run(context.Background(), &msgs)
	if res.Answer != "继续" {
		t.Fatalf("parent must continue after child failure, got %q", res.Answer)
	}
	if res.Failed {
		t.Fatalf("child failure must not fail the parent, got %+v", res)
	}
	var toolResult *llm.Block
	for _, b := range msgs[2].Blocks {
		if b.Type == llm.BlockToolResult && b.ID == "p1" {
			bc := b
			toolResult = &bc
		}
	}
	if toolResult == nil || !toolResult.IsError {
		t.Fatalf("task result in parent history must carry is_error, got %+v", toolResult)
	}
	if !strings.Contains(toolResult.Text, "boom") {
		t.Fatalf("parent-facing error must carry the child failure reason, got %q", toolResult.Text)
	}
}
