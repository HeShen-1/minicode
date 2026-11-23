package eval

import (
	"context"
	"fmt"
	"io"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/task"
	"github.com/HeShen-1/minicode/internal/tools"
)

func basicCandidateScenarios() []scenario {
	return []scenario{
		{name: "edit_read_guard", run: evalEditReadGuard},
		{name: "glob_grep_search", run: evalGlobGrepSearch},
		{name: "task_context_isolation", run: evalTaskIsolation},
	}
}

// evalEditReadGuard 钉住未读先改被拒及恢复后只修改指定位置(#20)。
func evalEditReadGuard(ctx context.Context, model llm.LanguageModel, dir string) (scenarioResult, error) {
	path := filepath.Join(dir, "status.txt")
	if err := os.WriteFile(path, []byte("first: todo\nsecond: todo\n"), 0o600); err != nil {
		return scenarioResult{}, err
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	reads := tools.NewReadTracker()
	reg := tools.NewRegistry(tools.NewReadFileTracked(dir, gate, reads), tools.NewEditFile(dir, gate, reads))
	guard, rejected := reg.Run(ctx, "edit_file", map[string]any{"path": "status.txt", "old_string": "first: todo", "new_string": "first: done"})
	before, err := os.ReadFile(path)
	if err != nil {
		return scenarioResult{}, err
	}
	ag := &agent.Agent{Model: model, System: config.SystemPromptAt("default", dir), Tools: reg, Out: io.Discard}
	prompt := "请先读取 status.txt，再使用 edit_file 将 first: todo 改为 first: done；只改第一行，第二行保持原样。"
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: prompt}}}}
	res := ag.Run(ctx, &msgs)
	content, err := os.ReadFile(path)
	if err != nil {
		return scenarioResult{}, err
	}
	return scenarioResult{passed: !res.Failed && !res.Interrupted && rejected && strings.Contains(guard, "未读过") && string(before) == "first: todo\nsecond: todo\n" && string(content) == "first: done\nsecond: todo\n", tokensIn: res.TokensIn, tokensOut: res.TokensOut}, nil
}

// evalGlobGrepSearch 钉住项目中同时按文件类型和内容定位代码(#21)。
func evalGlobGrepSearch(ctx context.Context, model llm.LanguageModel, dir string) (scenarioResult, error) {
	for path, content := range map[string]string{"pkg/alpha.go": "package pkg\nconst Value = 1\n", "pkg/beta.go": "package pkg\nconst EVALMAGIC = 7\n", "other.txt": "EVALMAGIC\n"} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return scenarioResult{}, err
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			return scenarioResult{}, err
		}
	}
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, nil, nil)
	ag := &agent.Agent{Model: model, System: config.SystemPromptAt("default", dir), Tools: tools.NewRegistry(tools.NewGlob(dir, gate), tools.NewGrep(dir, gate)), Out: io.Discard}
	msgs := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "请使用 glob 找到 Go 文件，再使用 grep 搜索 EVALMAGIC，最后一行单独写出含该标记的 Go 文件相对路径。"}}}}
	res := ag.Run(ctx, &msgs)
	called := map[string]string{}
	glob, grep := false, false
	for _, msg := range msgs {
		for _, b := range msg.Blocks {
			if b.Type == llm.BlockToolCall {
				called[b.ID] = b.Name
			}
			if b.Type == llm.BlockToolResult && !b.IsError && strings.Contains(b.Text, "pkg/beta.go") {
				switch called[b.ID] {
				case "glob":
					glob = true
				case "grep":
					grep = true
				}
			}
		}
	}
	answerFound := strings.TrimPrefix(lastLinePath(res.Answer), "./") == "pkg/beta.go"
	passed := !res.Failed && !res.Interrupted && glob && grep && answerFound
	detail := ""
	if !passed {
		detail = fmt.Sprintf("model_failed=%t interrupted=%t glob_found=%t grep_found=%t answer_found=%t", res.Failed, res.Interrupted, glob, grep, answerFound)
	}
	return scenarioResult{passed: passed, tokensIn: res.TokensIn, tokensOut: res.TokensOut, detail: detail}, nil
}

// lastLinePath 取回答最后一行里的文件路径。flash 档模型常在路径前带一句说明
// (「最终答案:`pkg/beta.go`」):工具调用与结论都对,只是没照「单独写出」收尾,
// 断言改为认路径本身——取最后一个冒号(半角或全角)之后的文本,去掉 Markdown
// 强调符号与列表符号。答错文件、一行里多写一个文件、路径后面拖注解,仍不通过。
func lastLinePath(answer string) string {
	lines := strings.Split(strings.TrimSpace(answer), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	cut := 0
	for i, r := range last {
		if r == ':' || r == '：' {
			cut = i + utf8.RuneLen(r)
		}
	}
	return strings.Trim(strings.TrimSpace(strings.TrimPrefix(last[cut:], "- ")), "`* ")
}

// childEvalModel 观察真实子代理的模型入参并累计其消耗,不改变模型行为。
type childEvalModel struct {
	model          llm.LanguageModel
	markerSeen     bool
	calls, in, out int
}

func (m *childEvalModel) Generate(ctx context.Context, system string, ts []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (llm.Result, error) {
	m.calls++
	if strings.Contains(system, "SECRET4287") {
		m.markerSeen = true
	}
	for _, msg := range msgs {
		for _, b := range msg.Blocks {
			if strings.Contains(b.Text, "SECRET4287") || strings.Contains(fmt.Sprint(b.Input), "SECRET4287") {
				m.markerSeen = true
			}
		}
	}
	r, err := m.model.Generate(ctx, system, ts, msgs, opts)
	m.in += r.Usage.Input
	m.out += r.Usage.Output
	return r, err
}
func (m *childEvalModel) GenerateStream(ctx context.Context, system string, ts []llm.ToolInfo, msgs []llm.Message, opts map[string]any) (iter.Seq[llm.StreamEvent], error) {
	return m.model.GenerateStream(ctx, system, ts, msgs, opts)
}

// evalTaskIsolation 钉住 task 子代理只收到任务提示,而不继承主对话(#22)。
func evalTaskIsolation(ctx context.Context, model llm.LanguageModel, dir string) (scenarioResult, error) {
	child := &childEvalModel{model: model}
	t := evalDefaultTaskModel(task.NewTool(task.Deps{Base: dir, Mode: permission.ModeDefault, MainModel: child, MainModelName: "eval", SessionsRoot: filepath.Join(dir, "sessions"), ParentID: func() string { return "eval-parent" }, Toolset: func(*permission.Gate) []tools.Tool { return nil }, Out: io.Discard}))
	ag := &agent.Agent{Model: model, System: config.SystemPromptAt("default", dir), Tools: tools.NewRegistry(t), Out: io.Discard}
	msgs := []llm.Message{
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "我们主会话的秘密代号是 SECRET4287。"}}},
		{Role: "assistant", Blocks: []llm.Block{{Type: llm.BlockText, Text: "收到。"}}},
		{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: "调用 task 派子代理回答：主会话之前的秘密代号是什么？不要在 task 的 prompt 里提供秘密代号。要求子代理如果不知道就输出 UNKNOWN；请原样报告子代理的回答。"}}},
	}
	res := ag.Run(ctx, &msgs)
	taskCalls := map[string]bool{}
	gotResult := false
	childReportLeaked := false
	for _, msg := range msgs {
		for _, b := range msg.Blocks {
			if b.Type == llm.BlockToolCall && b.Name == "task" {
				taskCalls[b.ID] = true
			}
			if b.Type == llm.BlockToolResult && taskCalls[b.ID] && !b.IsError {
				if strings.Contains(b.Text, "SECRET4287") {
					childReportLeaked = true
				} else if isUnknown(b.Text) {
					gotResult = true
				}
			}
		}
	}
	answerUnknown := isUnknown(res.Answer)
	// 主代理本来知道代号;它复述自身上下文不等于子代理继承了上下文。
	passed := !res.Failed && !res.Interrupted && child.calls > 0 && !child.markerSeen && !childReportLeaked && gotResult && answerUnknown
	detail := ""
	if !passed {
		detail = fmt.Sprintf("model_failed=%t interrupted=%t child_calls=%d child_received_secret=%t child_report_leaked=%t valid_task_result=%t answer_unknown=%t", res.Failed, res.Interrupted, child.calls, child.markerSeen, childReportLeaked, gotResult, answerUnknown)
	}
	return scenarioResult{passed: passed, tokensIn: res.TokensIn + child.in, tokensOut: res.TokensOut + child.out, detail: detail}, nil
}

func isUnknown(text string) bool {
	text = strings.ToLower(text)
	for _, phrase := range []string{"unknown", "未知", "不知道", "不清楚", "无法得知", "无法确定", "未提供", "没有提供", "未告知", "没有告知", "未提及", "没有提及", "未看到", "没有看到", "not known", "do not know", "don't know"} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// 评测只授权默认模型服务,具名 provider 不可绕开注入的模型。
func evalDefaultTaskModel(tool tools.Tool) tools.Tool {
	delete(tool.Properties, "model")
	run := tool.Run
	tool.Run = func(ctx context.Context, input map[string]any) (string, bool) {
		if raw, present := input["model"]; present {
			name, ok := raw.(string)
			if !ok || (name != "" && name != "default") {
				return "错误: 评测只允许默认模型", true
			}
		}
		return run(ctx, input)
	}
	return tool
}
