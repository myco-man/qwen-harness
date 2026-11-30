BIN    := qh
PREFIX ?= $(HOME)/.local
GOFILES := $(shell find . -name '*.go')

.PHONY: all
all: check build

# Local build, for poking at without touching the installed copy.
.PHONY: build
build:
	go build -o ./$(BIN) ./cmd/$(BIN)

# Installs over the copy on $PATH. qh is bound to Kitty keys, so a stale
# binary is a confusing failure — reinstall rather than testing ./qh and
# wondering why the keybinding behaves differently.
.PHONY: install
install:
	go build -o $(PREFIX)/bin/$(BIN) ./cmd/$(BIN)
	@echo "installed $(PREFIX)/bin/$(BIN)"

.PHONY: check
check: fmt vet test

.PHONY: test
test:
	go test ./...

.PHONY: vet
vet:
	go vet ./...

# gofmt -l prints offending files and exits 0, so the exit status has to be
# synthesised or CI would pass on unformatted code.
.PHONY: fmt
fmt:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "unformatted:"; echo "$$out"; exit 1; fi

.PHONY: clean
clean:
	rm -f ./$(BIN)

# Starts the local llama.cpp backend qh talks to. No-ops if one is already up.
.PHONY: backend
backend:
	./scripts/backend.sh
