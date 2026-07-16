BIN     := git-everref
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

PREFIX ?= $(HOME)/.local

.PHONY: all build install test integration lint fmt vet tidy clean ci

all: build

# install stays within POSIX/BSD install syntax (-d/-m only): GNU's -D
# does not exist on macOS.
install: build
	install -d $(PREFIX)/bin $(PREFIX)/share/man/man1
	install -m 755 $(BIN) $(PREFIX)/bin/git-everref
	ln -sf git-everref $(PREFIX)/bin/everref
	install -m 644 docs/man/everref.1 $(PREFIX)/share/man/man1/everref.1
	install -m 644 docs/man/git-everref.1 $(PREFIX)/share/man/man1/git-everref.1

build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) .

test:
	go test ./...

integration: build
	EVERREF=$(CURDIR)/$(BIN) bash test/integration/run.sh

lint: fmt vet tidy lint-shell

# The tidy check needs go >= 1.23 (-diff); an older toolchain — the module
# itself supports go 1.22 — skips it, the way lint-shell skips missing tools.
tidy:
	@out=$$(go mod tidy -diff 2>&1); code=$$?; \
	if echo "$$out" | grep -q 'flag provided but not defined'; then \
		echo "go mod tidy -diff needs go >= 1.23; skipping"; \
	elif [ $$code -ne 0 ]; then echo "$$out"; exit $$code; fi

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
