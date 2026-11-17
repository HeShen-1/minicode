.PHONY: build install test vet eval clean

build:
	go build -o bin/minicode ./cmd/minicode

install:
	go install ./cmd/minicode

test:
	go test -count=1 ./...

vet:
	go vet ./...

race:
	go test -race -count=1 ./...

eval:
	go run ./cmd/minicode eval

clean:
	rm -rf bin test
