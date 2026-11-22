package eval

import (
	"bytes"
	"testing"
)

func TestResultOutputIgnoresVariableMetrics(t *testing.T) {
	first := []record{{Name: "first", Pass: true, DurationMS: 2, TokensIn: 3}, {Name: "second", Pass: false}}
	second := []record{{Name: "first", Pass: true, DurationMS: 999, TokensIn: 44}, {Name: "second", Pass: false, Error: "模型失败"}}
	var a, b bytes.Buffer
	writeResults(&a, first)
	writeResults(&b, second)
	if a.String() != b.String() || a.String() != "✅ first\n❌ second\n" {
		t.Fatalf("输出不稳定: %q / %q", a.String(), b.String())
	}
}
