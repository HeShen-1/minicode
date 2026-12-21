BUILDINFO_PKG := github.com/HeShen-1/minicode/internal/buildinfo

define run_go_with_buildinfo
	@set -eu; \
	ver='$(subst ','\'',$(value VERSION))'; \
	commit='$(subst ','\'',$(value COMMIT))'; \
	date='$(subst ','\'',$(value DATE))'; \
	dirty=0; \
	if [ -n "$$(git status --porcelain 2>/dev/null || true)" ]; then dirty=1; fi; \
	if [ -z "$$ver" ]; then \
		ver="$$(git describe --tags --dirty 2>/dev/null || echo dev)"; \
		if [ "$$dirty" = 1 ]; then \
			case "$$ver" in *-dirty) ;; *) ver="$${ver}-dirty" ;; esac; \
		fi; \
	fi; \
	if [ -z "$$commit" ]; then \
		commit="$$(git rev-parse --short=12 HEAD 2>/dev/null || echo none)"; \
		if [ "$$dirty" = 1 ] && [ "$$commit" != "none" ]; then \
			case "$$commit" in *-dirty) ;; *) commit="$${commit}-dirty" ;; esac; \
		fi; \
	fi; \
	if [ -z "$$date" ]; then \
		date="$$(date -u +%Y-%m-%dT%H:%M:%SZ)"; \
	fi; \
	ldquote() { \
		case "$$1" in \
			*"'"*) \
				case "$$1" in \
					*'"'*) \
						case "$$1" in *[[:space:]]*) echo "error: ldflags value cannot contain whitespace with both quote types: $$1" >&2; exit 1 ;; esac; \
						printf '%s' "$$1" ;; \
					*) printf '"%s"' "$$1" ;; \
				esac ;; \
			*) printf "'%s'" "$$1" ;; \
		esac; \
	}; \
	ldflags="-s -w -X $$(ldquote "$(BUILDINFO_PKG).Version=$$ver") -X $$(ldquote "$(BUILDINFO_PKG).Commit=$$commit") -X $$(ldquote "$(BUILDINFO_PKG).Date=$$date")"; \
	exec go $(1) -ldflags "$$ldflags" $(2)
endef

.PHONY: build install fmt-check test vet race race-internal race-cmd check hooks eval clean

build:
	$(call run_go_with_buildinfo,build,-o bin/minicode ./cmd/minicode)

install:
	$(call run_go_with_buildinfo,install,./cmd/minicode)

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

race-cmd:
	go test -race -count=1 ./cmd/minicode/...

check:
	./scripts/check.sh

hooks:
	git config core.hooksPath .githooks
	@echo "Git hooks enabled at .githooks/"

eval:
	go run ./cmd/minicode eval

clean:
	rm -rf bin test
