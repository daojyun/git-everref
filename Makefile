BIN     := everref
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all build test integration lint fmt vet clean ci

all: build

build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) .

test:
	go test ./...

integration: build
	EVERREF=$(CURDIR)/$(BIN) bash test/integration/run.sh

lint: fmt vet

fmt:
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...

clean:
	rm -f $(BIN)

ci: lint test integration
