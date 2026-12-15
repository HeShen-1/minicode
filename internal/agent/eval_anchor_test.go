package agent

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// TestEvalSelfKnowledgeRunAnchor 防止评测任务 self_knowledge 静默回归。
// internal/eval/eval.go 要求模型分页读 agent.go.txt 前 90 行找到 (*Agent).Run 签名；
// #47 曾在 agent.go 顶部堆放端口接口把 Run 挤过第 90 行，导致 eval 静默降到 9/10（96192eb 才发现）。
// 留 5 行安全余量（<= 85 行），新增端口类型请放 sinks.go / plan.go 等拆分文件。
func TestEvalSelfKnowledgeRunAnchor(t *testing.T) {
	const maxRunLine = 85

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "agent.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 internal/agent/agent.go 失败: %v", err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Run" || fn.Recv == nil {
			continue
		}
		line := fset.Position(fn.Pos()).Line
		if line > maxRunLine {
			t.Fatalf("(*Agent).Run 落到 agent.go 第 %d 行（上限 %d，评测 self_knowledge 只读前 90 行）——请把新增端口/辅助类型拆到独立文件",
				line, maxRunLine)
		}
		return
	}
	t.Fatal("未在 internal/agent/agent.go 找到 (*Agent).Run 方法")
}
