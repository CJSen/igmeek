# igmeek — 只负责编译这一个二进制，不做别的事。
#
#   make          编译到 ./igmeek
#   make install  编译并安装到 $GOBIN
#   make test     跑测试
#   make check    fmt + vet + test + build
#   make clean    删掉产物

BINARY  := igmeek
MODULE  := github.com/CJSen/igmeek
PKG     := $(MODULE)/internal/cmd

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS := -s -w \
	-X '$(PKG).Version=$(VERSION)' \
	-X '$(PKG).Commit=$(COMMIT)' \
	-X '$(PKG).Date=$(DATE)'

GOFLAGS := -trimpath

.PHONY: all build install test vet fmt check clean

all: build

build:
	CGO_ENABLED=0 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BINARY) .

install:
	CGO_ENABLED=0 go install $(GOFLAGS) -ldflags "$(LDFLAGS)" .

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -l -w .

check: fmt vet test build

clean:
	rm -f $(BINARY)
