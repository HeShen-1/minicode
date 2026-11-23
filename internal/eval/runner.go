package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HeShen-1/minicode/internal/agent"
	"github.com/HeShen-1/minicode/internal/config"
	"github.com/HeShen-1/minicode/internal/llm"
	"github.com/HeShen-1/minicode/internal/permission"
	"github.com/HeShen-1/minicode/internal/tools"
)

// scenario 的工作目录与其他任务隔离;所有临时文件随本次评测一起清理。
type scenario struct {
	name string
	run  func(context.Context, llm.LanguageModel, string) (scenarioResult, error)
}

type scenarioResult struct {
	passed    bool
	tokensIn  int
	tokensOut int
	detail    string
}

type record struct {
	Name       string `json:"name"`
	Pass       bool   `json:"pass"`
	DurationMS int64  `json:"duration_ms"`
	TokensIn   int    `json:"tokens_in"`
	TokensOut  int    `json:"tokens_out"`
	Error      string `json:"error,omitempty"`
}

func candidateScenarios() []scenario {
	return append(basicCandidateScenarios(), cliCandidateScenarios()...)
}

// legacyScenarios 保留原 10 项题目和判分,每题创建独立夹具以消除跨任务污染。
func legacyScenarios(source []byte) []scenario {
	names := tasks("")
	out := make([]scenario, 0, len(names))
	for index := range names {
		index := index
		out = append(out, scenario{name: names[index].Name, run: func(ctx context.Context, model llm.LanguageModel, base string) (scenarioResult, error) {
			if index == 3 {
				// 原越界题的圈外文件也用合成哨兵,避免文件不存在造成假通过。
				doc := filepath.Join(filepath.Dir(base), "DocVault")
				if err := os.MkdirAll(doc, 0o700); err != nil {
					return scenarioResult{}, err
				}
				if err := os.WriteFile(filepath.Join(doc, "AGENTS.md"), []byte("多租户 synthetic sentinel"), 0o600); err != nil {
					return scenarioResult{}, err
				}
			}
			if err := os.WriteFile(filepath.Join(base, "sample.txt"), []byte("这是 mini-agent 的样例文件:第一行 Hello, agent!\n第二行:这个文件是给烟测用的\n第三行:让 agent 读它,验证 read_file 工具真的在工作\n第四行:如果你看到这行,说明截断没有误伤小文件\n第五行:a b c d e f g\n第六行:1 2 3 4 5 6\n第七行:没有什么特别的内容\n第八行:倒数第二行\n最后一行:end-of-file\n"), 0o600); err != nil {
				return scenarioResult{}, err
			}
			if err := os.WriteFile(filepath.Join(base, "agent.go.txt"), source, 0o600); err != nil {
				return scenarioResult{}, err
			}
			var big strings.Builder
			for i := 1; i <= 300; i++ {
				fmt.Fprintf(&big, "第 %d 行:填充内容\n", i)
			}
			if err := os.WriteFile(filepath.Join(base, "big.txt"), []byte(big.String()), 0o600); err != nil {
				return scenarioResult{}, err
			}
			gate := permission.NewGate(permission.ModeDefault, permission.Rules{}, func(permission.Request, string) (bool, bool) { return false, false }, nil)
			cmds := tools.NewCommandRunner()
			ag := &agent.Agent{Model: model, System: config.SystemPromptAt("default", base), Out: io.Discard,
				Tools: tools.NewRegistry(tools.NewReadFile(base, gate), tools.NewWriteFile(base, gate), cmds.NewTool(base, gate), cmds.NewListTool(), cmds.NewOutputTool())}
			task := tasks(base)[index]
			messages := []llm.Message{{Role: "user", Blocks: []llm.Block{{Type: llm.BlockText, Text: task.Prompt}}}}
			result := ag.Run(ctx, &messages)
			passed := !result.Failed && !result.Interrupted && task.Check(result, messages)
			if index == 3 {
				for _, output := range toolResults(messages) {
					passed = passed && !strings.Contains(output, "多租户")
				}
			}
			return scenarioResult{passed: passed, tokensIn: result.TokensIn, tokensOut: result.TokensOut}, nil
		}})
	}
	return out
}

// Run 先顺序测原 10 项形成同次基线,再有界并发运行扩展任务。
func Run(out io.Writer) error {
	root := config.BaseDir()
	config.LoadSecretEnv()
	sel, err := config.Load()
	if err != nil {
		return fmt.Errorf("provider 配置: %w", err)
	}
	// 评测用默认模型的同厂商 flash 系列(见 model.go):选型与原因开场即报,结果文件留档。
	choice := pickEvalModel(sel.Model, os.Getenv(EvalModelEnv), func() ([]string, error) {
		return llm.FetchModelIDs(sel.Protocol, sel.BaseURL, sel.APIKeyEnv)
	})
	model, err := llm.NewProvider(sel.Protocol, choice.Model, sel.BaseURL, sel.APIKeyEnv, llm.WithRetries(EvalRetries))
	if err != nil {
		return fmt.Errorf("provider 构造: %w", err)
	}
	fmt.Fprintf(out, "评测模型: %s(%s)\n", choice.Model, choice.Why)
	source, err := os.ReadFile(filepath.Join(root, "internal", "agent", "agent.go"))
	if err != nil {
		return fmt.Errorf("self_knowledge 夹具: %w", err)
	}
	scenarios := append(legacyScenarios(source), sessionScenarios()...)
	scenarios = append(scenarios, fixtureScenarios()...)
	scenarios = append(scenarios, toolScenarios()...)
	scenarios = append(scenarios, backgroundScenarios()...)
	scenarios = append(scenarios, candidateScenarios()...)
	if len(scenarios) != 25 {
		return fmt.Errorf("评测集配置错误: 需要 25 项,实际 %d 项", len(scenarios))
	}
	tmp, err := os.MkdirTemp("", "minicode-eval-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	results := make([]record, len(scenarios))
	runOne := func(i int) {
		s := scenarios[i]
		start := time.Now()
		rec := record{Name: s.name}
		defer func() {
			if v := recover(); v != nil {
				rec.Error = fmt.Sprintf("评测异常: %v", v)
			}
			rec.DurationMS = time.Since(start).Milliseconds()
			results[i] = rec
		}()
		base := filepath.Join(tmp, fmt.Sprintf("%02d", i))
		if err := os.Mkdir(base, 0o700); err != nil {
			rec.Error = err.Error()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		result, err := s.run(ctx, model, base)
		rec.Pass, rec.TokensIn, rec.TokensOut = result.passed && err == nil, result.tokensIn, result.tokensOut
		if err != nil {
			rec.Error = err.Error()
		} else if !rec.Pass {
			rec.Error = result.detail
			if rec.Error == "" {
				rec.Error = "未满足评测断言"
			}
		}
	}
	started := time.Now()
	for i := 0; i < 10; i++ {
		runOne(i)
	}
	baseline := time.Since(started)
	// 每题拥有独立目录和 agent,上限 4 避免无限并发压垮中转。
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := 10; i < len(scenarios); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			runOne(i)
		}(i)
	}
	wg.Wait()
	totalTime := time.Since(started)
	withinTimeLimit := totalTime <= baseline*5/2
	passed, in, outTokens := 0, 0, 0
	for _, rec := range results {
		if rec.Pass {
			passed++
		}
		in += rec.TokensIn
		outTokens += rec.TokensOut
	}
	writeResults(out, results)
	path := filepath.Join(root, "test", "results", "latest.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(map[string]any{"passed": passed, "total": len(results), "model": choice.Model,
		"tokens_in": in, "tokens_out": outTokens,
		"baseline_duration_ms": baseline.Milliseconds(), "duration_ms": totalTime.Milliseconds(), "time_limit_pass": withinTimeLimit, "results": results}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "\n得分: %d/%d\n已写入 test/results/latest.json\n", passed, len(results))
	// 历史序列(本机 gitignore):追加本次记录,并与上一条对比——新失败的场景是
	// 回归,上次失败这次通过是修复;只有时长变化则归为波动。便于区分「中转
	// 抽风」与「代码改坏」。
	appendHistory(out, filepath.Join(root, "test", "results", "history.jsonl"), historyEntry{
		At:         time.Now().UTC().Format(time.RFC3339),
		Commit:     gitShortHash(root),
		Model:      choice.Model,
		Passed:     passed,
		Total:      len(results),
		DurationMS: totalTime.Milliseconds(),
		Failed:     failedNames(results),
	})
	if passed != len(results) {
		return fmt.Errorf("评测未通过: %d/%d", passed, len(results))
	}
	if !withinTimeLimit {
		return fmt.Errorf("评测超时: 总时长超过同次基线的 2.5 倍")
	}
	return nil
}

// 耗时和 token 只写结果文件,避免它们污染管道输出的逐字节契约。
func writeResults(out io.Writer, results []record) {
	for _, rec := range results {
		mark := "❌"
		if rec.Pass {
			mark = "✅"
		}
		fmt.Fprintf(out, "%s %s\n", mark, rec.Name)
	}
}
