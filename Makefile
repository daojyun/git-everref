BIN     := git-everref
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

PREFIX ?= $(HOME)/.local

.PHONY: all build install test integration lint fmt vet clean ci

all: build

install: build
	install -Dm755 $(BIN) $(PREFIX)/bin/git-everref
	ln -sf git-everref $(PREFIX)/bin/everref
	install -Dm644 docs/man/everref.1 $(PREFIX)/share/man/man1/everref.1
	install -Dm644 docs/man/git-everref.1 $(PREFIX)/share/man/man1/git-everref.1

build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) .

test:
	go test ./...

integration: build
	EVERREF=$(CURDIR)/$(BIN) bash test/integration/run.sh

lint: fmt vet lint-shell

fmt:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...

# Optional deeper Go analysis; not part of ci to keep it dependency-free.
staticcheck:
	go run honnef.co/go/tools/cmd/staticcheck@latest ./...

# Shell scripts must satisfy shellcheck and shfmt; skipped gracefully where
# the tools are not installed.
lint-shell:
	@if command -v shellcheck >/dev/null; then \
		shellcheck --external-sources --source-path=SCRIPTDIR test/integration/*.sh; \
	else echo "shellcheck not installed; skipping"; fi
	@if command -v shfmt >/dev/null; then \
		shfmt --diff test/integration/*.sh; \
	else echo "shfmt not installed; skipping"; fi

clean:
	rm -f $(BIN)

ci: lint test integration
