package eval

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

func backgroundScenarios() []scenario {
	return []scenario{{name: "background_command", run: backgroundEval}}
}

func backgroundEval(ctx context.Context, model llm.LanguageModel, base string) (scenarioResult, error) {
	// 钉住超时转后台:工具返回后 agent 能继续,后台进程最终写出结果并退出。
	const command = "sleep 1; printf BG_DONE > background_done.txt"
	gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, func(req permission.Request, _ string) (bool, bool) {
		return req.Command == command, false
	}, nil)
	runner := tools.NewCommandRunner(tools.WithCommandTimeout(100 * time.Millisecond))
	defer runner.Background().KillAll()
	tool := runner.NewTool(base, gate)
	run := tool.Run
	backgrounded := false
	tool.Run = func(ctx context.Context, input map[string]any) (string, bool) {
		output, failed := run(ctx, input)
		if !failed && strings.Contains(output, "已转后台任务") && runner.Background().Live() == 1 {
			backgrounded = true
		}
		return output, failed
	}
	ag := agent.Agent{Model: model, System: config.SystemPromptAt("default", base), Tools: tools.NewRegistry(tool), Out: io.Discard, MaxTurns: 4}
	msgs := []llm.Message{sessionEvalMsg("user", "请调用 run_command 执行命令 `"+command+"`。工具返回后立即回答 CONTINUE_OK，不要等待后台任务。")}
	answer := ag.Run(ctx, &msgs)
	result := scenarioResult{tokensIn: answer.TokensIn, tokensOut: answer.TokensOut}
	if answer.Failed || answer.Interrupted || !backgrounded || !strings.Contains(answer.Answer, "CONTINUE_OK") {
		return result, nil
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		jobs := runner.Background().List()
		if len(jobs) == 1 && jobs[0].Done {
			contents, err := os.ReadFile(filepath.Join(base, "background_done.txt"))
			result.passed = err == nil && string(contents) == "BG_DONE" && jobs[0].ExitCode == 0
			return result, nil
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-deadline.C:
			return result, nil
		case <-ticker.C:
		}
	}
}
