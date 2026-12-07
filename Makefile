BINARY := lazycvs
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -ldflags "-s -w -X main.version=$(VERSION)"

.PHONY: build release clean demo demo-setup demo-clean check check-fast test hooks

build:
	go build $(LDFLAGS) -o $(BINARY) .

# Gate: gofmt-clean + vet + tests. Fails loud with the offending files —
# a `gofmt -l` listing alone exits 0 and the drift goes unnoticed (that's
# how 23 files drifted before the 2026-08 normalization).
check:
	@fmt_out="$$(gofmt -l .)"; \
	if [ -n "$$fmt_out" ]; then \
		echo "gofmt needed on:"; echo "$$fmt_out"; exit 1; \
	fi
	go vet ./...
	go test ./...

# The fast stage, what the pre-commit hook runs: the same gate without
# the tests that build a real cvs repository (they skip under -short).
# Run `make check` before a push or when cvs behaviour is touched.
check-fast:
	@fmt_out="$$(gofmt -l .)"; \
	if [ -n "$$fmt_out" ]; then \
		echo "gofmt needed on:"; echo "$$fmt_out"; exit 1; \
	fi
	go vet ./...
	go test -short ./...

test:
	go test ./...

# Once per clone: git runs scripts/hooks/pre-commit before every commit.
# It runs `make check-fast` on the state being committed (see the script).
hooks:
	git config core.hooksPath scripts/hooks
	@echo "pre-commit hook enabled (scripts/hooks/pre-commit)"

release: clean
	GOOS=linux   GOARCH=amd64 go build $(LDFLAGS) -o dist/$(BINARY)-linux-amd64 .
	GOOS=darwin  GOARCH=amd64 go build $(LDFLAGS) -o dist/$(BINARY)-darwin-amd64 .
	GOOS=darwin  GOARCH=arm64 go build $(LDFLAGS) -o dist/$(BINARY)-darwin-arm64 .
	GOOS=windows GOARCH=amd64 go build $(LDFLAGS) -o dist/$(BINARY)-windows-amd64.exe .

# Build the binary, generate a self-contained CVS demo working copy (history +
# real merge conflict), and launch lazycvs against it. Use this to exercise
# every TUI feature without needing a CVS server.
# Demo dir is prefixed with `_` so `go build ./...` and other Go tooling
# skip it (Go ignores _-prefixed directories during recursive walks).
DEMO_DIR := _lazycvs-demo

demo: build
	./scripts/demo.py ./$(DEMO_DIR)
	@echo
	@echo "==> launching lazycvs in $(CURDIR)/$(DEMO_DIR)/wc"
	@echo
	@cd $(DEMO_DIR)/wc && $(CURDIR)/$(BINARY)

# Setup only — generate the demo working copy without launching lazycvs.
# Useful if you want to inspect the demo state with cvs/your editor first.
demo-setup: build
	./scripts/demo.py ./$(DEMO_DIR)

demo-clean:
	rm -rf $(DEMO_DIR)

clean:
	rm -rf $(BINARY) dist/
