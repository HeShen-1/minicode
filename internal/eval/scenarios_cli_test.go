package eval

import (
	"context"
	"testing"
	"time"
)

func TestCLICandidateScenariosUseRunnerAndPrint(t *testing.T) {
	for _, sc := range cliCandidateScenarios() {
		t.Run(sc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			result, err := sc.run(ctx, nil, t.TempDir())
			if err != nil || !result.passed || result.tokensIn != 0 || result.tokensOut != 0 {
				t.Fatalf("Runner 和非交互 CLI 应满足会话契约: result=%+v err=%v", result, err)
			}
		})
	}
}
