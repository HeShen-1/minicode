.PHONY: build install fmt-check test vet race race-internal check hooks eval clean

build:
	go build -o bin/minicode ./cmd/minicode

install:
	go install ./cmd/minicode

fmt-check:
	@unformatted="$$(gofmt -l cmd internal)"; \
	if [ -n "$$unformatted" ]; then \
		echo "未通过 gofmt，请运行 gofmt -w:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

test:
	go test -count=1 ./...

vet:
	go vet ./...

race:
	go test -race -count=1 ./...

race-internal:
	go test -race -count=1 ./internal/...

check:
	./scripts/check.sh

hooks:
	git config core.hooksPath .githooks
	@echo "Git hooks enabled at .githooks/"

eval:
	go run ./cmd/minicode eval

clean:
	rm -rf bin test
