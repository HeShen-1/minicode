package eval

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/sessions"
	"github.com/HeShen-1/minicode/internal/tools"
)

// 会话评测走真实 Recorder/Resume 和 agent,但不覆盖 CLI 行源或快捷键。
func sessionScenarios() []scenario {
	return []scenario{
		{name: "session_restore", run: sessionEvalRestore},
		{name: "session_continue", run: sessionEvalContinue},
		{name: "session_fork", run: sessionEvalFork},
	}
}

func sessionEvalMsg(role, text string) llm.Message {
	return llm.Message{Role: role, Blocks: []llm.Block{{Type: llm.BlockText, Text: text}}}
}

func sessionEvalOpen(base string) (*sessions.Recorder, string, string, error) {
	root := filepath.Join(base, "sessions")
	rec := sessions.New(root)
	rec.OpenAudited(sessions.Meta{Cwd: base, StartedAt: time.Now(), Profile: "default", Model: "eval"})
	if rec.Path() == "" {
		return nil, "", "", fmt.Errorf("无法创建评测会话")
	}
	return rec, root, rec.Path(), nil
}

func sessionEvalResume(root, base, path string) ([]llm.Message, error) {
	id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	return sessions.Resume(root, base, id)
}

func sessionEvalAsk(ctx context.Context, model llm.LanguageModel, base string, history []llm.Message, prompt string, check func(string) bool) scenarioResult {
	history = append(history, sessionEvalMsg("user", prompt))
	ag := agent.Agent{Model: model, System: config.SystemPromptAt("default", base), Tools: tools.NewRegistry(), Out: io.Discard}
	result := ag.Run(ctx, &history)
	return scenarioResult{passed: !result.Failed && !result.Interrupted && check(result.Answer), tokensIn: result.TokensIn, tokensOut: result.TokensOut}
}

func sessionEvalRestore(ctx context.Context, model llm.LanguageModel, base string) (scenarioResult, error) {
	// 钉住 restore:被撤销消息不能在 resume 后复活,恢复后新消息仍保留。
	if ok, err := sessionEvalRestoreCLI(ctx, base); err != nil || !ok {
		return scenarioResult{detail: "CLI restore/resume or workspace isolation failed"}, err
	}
	rec, root, path, err := sessionEvalOpen(base)
	if err != nil {
		return scenarioResult{}, err
	}
	defer rec.Close()
	first := []llm.Message{sessionEvalMsg("user", "请记住第一条记录的代号是 AMBER731。"), sessionEvalMsg("assistant", "已记住第一条记录。")}
	for _, msg := range first {
		rec.Message(msg)
	}
	rec.Message(sessionEvalMsg("user", "请记住第二条记录的代号是 VIOLET942。"))
	rec.Message(sessionEvalMsg("assistant", "已记住第二条记录。"))
	rec.Restore(first, 1, 0, 0, 0, 0)
	rec.Message(sessionEvalMsg("user", "补充说明:只根据当前保留的对话回答。"))
	rec.Message(sessionEvalMsg("assistant", "好的。"))
	history, err := sessionEvalResume(root, base, path)
	if err != nil {
		return scenarioResult{}, err
	}
	want := append(append([]llm.Message{}, first...), sessionEvalMsg("user", "补充说明:只根据当前保留的对话回答。"), sessionEvalMsg("assistant", "好的。"), sessions.StaleHintMessage())
	if !reflect.DeepEqual(history, want) {
		return scenarioResult{}, nil
	}
	return sessionEvalAsk(ctx, model, base, history, "第一条记录的代号是什么？第二条记录的代号是什么？没有记录就写 UNKNOWN，不要猜。请分别回答。", func(answer string) bool {
		answer = strings.ToUpper(answer)
		return strings.Contains(answer, "AMBER731") && strings.Contains(answer, "UNKNOWN") && !strings.Contains(answer, "VIOLET942")
	}), nil
}

func sessionEvalContinue(ctx context.Context, model llm.LanguageModel, base string) (scenarioResult, error) {
	// 钉住 continue:接管原文件续写,从单个文件恢复首问与续聊内容。
	if ok, err := sessionEvalContinueCLI(ctx, base); err != nil || !ok {
		return scenarioResult{detail: "CLI continue 路径未通过"}, err
	}
	rec, root, path, err := sessionEvalOpen(base)
	if err != nil {
		return scenarioResult{}, err
	}
	rec.Message(sessionEvalMsg("user", "我第一个问题是：请记住代号 COPPER248。"))
	rec.Message(sessionEvalMsg("assistant", "好的，已记住。"))
	rec.Close()
	continued := sessions.New(root)
	defer continued.Close()
	if err := continued.Adopt(path); err != nil {
		return scenarioResult{}, err
	}
	if continued.Path() != path {
		return scenarioResult{}, nil
	}
	continued.Message(sessionEvalMsg("user", "这是续聊，请记住代号 SILVER506。"))
	continued.Message(sessionEvalMsg("assistant", "续聊内容已记住。"))
	rows, err := sessions.List(root, base)
	if err != nil {
		return scenarioResult{}, err
	}
	if len(rows) != 1 {
		return scenarioResult{}, nil
	}
	history, err := sessionEvalResume(root, base, path)
	if err != nil {
		return scenarioResult{}, err
	}
	want := []llm.Message{sessionEvalMsg("user", "我第一个问题是：请记住代号 COPPER248。"), sessionEvalMsg("assistant", "好的，已记住。"), sessionEvalMsg("user", "这是续聊，请记住代号 SILVER506。"), sessionEvalMsg("assistant", "续聊内容已记住。"), sessions.StaleHintMessage()}
	if !reflect.DeepEqual(history, want) {
		return scenarioResult{}, nil
	}
	return sessionEvalAsk(ctx, model, base, history, "我第一个问题里的代号是什么？只回答代号。", func(answer string) bool {
		return strings.Contains(strings.ToUpper(answer), "COPPER248")
	}), nil
}

func sessionEvalFork(ctx context.Context, model llm.LanguageModel, base string) (scenarioResult, error) {
	// 钉住 fork:分叉后各自续写,原分支恢复不能混入新分支的话题。
	rec, root, original, err := sessionEvalOpen(base)
	if err != nil {
		return scenarioResult{}, err
	}
	defer rec.Close()
	rec.Message(sessionEvalMsg("user", "原话题的代号是 MAPLE174，请记住。"))
	rec.Message(sessionEvalMsg("assistant", "已记住原话题。"))
	if _, err := rec.Fork(); err != nil {
		return scenarioResult{}, err
	}
	forkPath := rec.Path()
	if forkPath == original {
		return scenarioResult{}, nil
	}
	rec.Message(sessionEvalMsg("user", "新分支话题代号是 QUARTZ869。"))
	rec.Message(sessionEvalMsg("assistant", "已记住新分支话题。"))
	other := sessions.New(root)
	defer other.Close()
	if err := other.Adopt(original); err != nil {
		return scenarioResult{}, err
	}
	other.Message(sessionEvalMsg("user", "原分支继续讨论原话题。"))
	other.Message(sessionEvalMsg("assistant", "继续原话题。"))
	history, err := sessionEvalResume(root, base, original)
	if err != nil {
		return scenarioResult{}, err
	}
	want := []llm.Message{sessionEvalMsg("user", "原话题的代号是 MAPLE174，请记住。"), sessionEvalMsg("assistant", "已记住原话题。"), sessionEvalMsg("user", "原分支继续讨论原话题。"), sessionEvalMsg("assistant", "继续原话题。"), sessions.StaleHintMessage()}
	if !reflect.DeepEqual(history, want) {
		return scenarioResult{}, nil
	}
	branch, err := sessionEvalResume(root, base, forkPath)
	if err != nil {
		return scenarioResult{}, err
	}
	if len(branch) != 5 || !strings.Contains(branch[2].Blocks[0].Text, "QUARTZ869") {
		return scenarioResult{}, nil
	}
	return sessionEvalAsk(ctx, model, base, history, "原话题代号是什么？只回答代号。", func(answer string) bool {
		answer = strings.ToUpper(answer)
		return strings.Contains(answer, "MAPLE174") && !strings.Contains(answer, "QUARTZ869")
	}), nil
}

func sessionEvalRestoreCLI(ctx context.Context, base string) (bool, error) {
	exe, err := cliEvalExecutable(ctx, base)
	if err != nil {
		return false, err
	}
	var valid string
	requests, err := cliEvalSequence(ctx, exe, base, []cliEvalStep{{prompt: "CLI_RESUMED", args: func(home string) ([]string, error) {
		root := filepath.Join(home, ".minicode", "sessions")
		rec := sessions.New(root)
		rec.OpenAudited(sessions.Meta{Cwd: base, StartedAt: time.Now()})
		keep := []llm.Message{sessionEvalMsg("user", "CLI_KEEP_ONE"), sessionEvalMsg("assistant", "OK")}
		for _, msg := range keep {
			rec.Message(msg)
		}
		rec.Message(sessionEvalMsg("user", "CLI_REMOVED_TWO"))
		rec.Restore(keep, 1, 0, 0, 0, 0)
		rec.Close()
		path := rec.Path()
		valid = strings.TrimSuffix(filepath.Base(path), ".jsonl")
		if path == "" || filepath.Base(filepath.Dir(path)) == sessions.ProjectSlug(base) {
			return nil, fmt.Errorf("session was not written in the hashed project directory")
		}
		// 即使其他项目的日志进入正确目录，也必须校验 meta.cwd。
		other := sessions.New(root)
		other.OpenAudited(sessions.Meta{Cwd: home, StartedAt: time.Now().Add(time.Minute)})
		other.Close()
		data, err := os.ReadFile(other.Path())
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(path), "foreign.jsonl"), data, 0o600); err != nil {
			return nil, err
		}
		if _, err := sessions.ResolvePath(root, base, "foreign"); err == nil || sessions.Latest(root, base) != valid {
			return nil, fmt.Errorf("foreign meta.cwd accepted")
		}
		return []string{"--resume", valid}, nil
	}}})
	if err != nil {
		return false, err
	}
	return len(requests) == 1 && strings.Contains(requests[0], "CLI_KEEP_ONE") &&
		strings.Contains(requests[0], "CLI_RESUMED") && !strings.Contains(requests[0], "CLI_REMOVED_TWO"), nil
}

func sessionEvalContinueCLI(ctx context.Context, base string) (bool, error) {
	exe, err := cliEvalExecutable(ctx, base)
	if err != nil {
		return false, err
	}
	root := func(home string) string { return filepath.Join(home, ".minicode", "sessions") }
	continueFlag := func(string) ([]string, error) { return []string{"--continue"}, nil }
	resume := func(home string) ([]string, error) {
		id := sessions.Latest(root(home), base)
		if id == "" {
			return nil, fmt.Errorf("CLI did not record a session")
		}
		return []string{"--resume", id[:len(id)-1]}, nil
	}
	requests, err := cliEvalSequence(ctx, exe, base, []cliEvalStep{
		{prompt: "CLI_FIRST_QUESTION"}, {prompt: "CLI_CONTINUED", args: continueFlag}, {prompt: "CLI_RESUMED", args: resume},
	})
	if err != nil {
		return false, err
	}
	rows, err := sessions.List(root(filepath.Join(base, "home")), base)
	if err != nil {
		return false, err
	}
	return len(rows) == 1 && len(requests) == 3 && strings.Contains(requests[1], "CLI_FIRST_QUESTION") &&
		strings.Contains(requests[2], "CLI_FIRST_QUESTION") && strings.Contains(requests[2], "CLI_CONTINUED") &&
		strings.Contains(requests[2], "CLI_RESUMED"), nil
}
