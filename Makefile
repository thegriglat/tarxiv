GO       ?= go
BIN      := bin/tarxiv
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X main.version=$(VERSION)
GOLANGCI := $(shell command -v golangci-lint 2>/dev/null)

.PHONY: all build test lint fmt clean

all: build test lint

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/tarxiv

test:
	$(GO) test -race ./...

lint:
ifdef GOLANGCI
	$(GOLANGCI) run ./...
else
	@echo "golangci-lint not found: running go vet + gofmt check"
	$(GO) vet ./...
	@out=$$(gofmt -l $$($(GO) list -f '{{.Dir}}' ./...)); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
endif

fmt:
	gofmt -w .

clean:
	$(GO) clean
	rm -f $(BIN)
