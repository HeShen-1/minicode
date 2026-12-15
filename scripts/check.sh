#!/usr/bin/env bash
# 项目级防返工自动化检查入口：
#   scripts/check.sh          全量门禁（gofmt + build + vet + test + internal race）
#   scripts/check.sh --quick  快速门禁（供 pre-commit 使用：gofmt + 架构/规格/锚点单测 + vet）
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

# 本机 /tmp 可能有配额限制；未显式设置时优先复用用户 go-tmp 目录。
if [[ -z "${GOTMPDIR:-}" && -d "${HOME:-}/.cache/go-tmp" ]]; then
	export GOTMPDIR="$HOME/.cache/go-tmp"
fi
if [[ -z "${TMPDIR:-}" && -n "${GOTMPDIR:-}" ]]; then
	export TMPDIR="$GOTMPDIR"
fi

echo "[check] 1. gofmt"
unformatted="$(gofmt -l cmd internal)"
if [[ -n "$unformatted" ]]; then
	echo "以下文件未通过 gofmt（请先执行 gofmt -w）：" >&2
	echo "$unformatted" >&2
	exit 1
fi

if [[ "${1:-}" == "--quick" ]]; then
	echo "[check] 2. architecture / spec / eval-anchor guards"
	go test -count=1 ./internal/tui -run '^TestArch'
	go test -count=1 ./internal/agent -run '^TestEvalSelfKnowledgeRunAnchor$'
	go test -count=1 ./internal/theme -run '^TestBuiltinThemesMatchSpec$'
	go test -count=1 ./cmd/minicode -run '^TestArch'

	echo "[check] 3. go vet"
	go vet ./...
	echo "[check] quick gate passed."
	exit 0
fi

echo "[check] 2. go build"
go build -o bin/minicode ./cmd/minicode

echo "[check] 3. go vet"
go vet ./...

echo "[check] 4. go test (含依赖 DAG / stdout 隔离 / 架构棘轮 / 主题规格 / 管道字节契约 / eval 锚点)"
go test -count=1 ./...

echo "[check] 5. go test -race ./internal/..."
go test -race -count=1 ./internal/...

echo "[check] full gate passed."
