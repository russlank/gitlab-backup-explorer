# Developer entry points. CI runs ci/gates.sh directly.
MODULE  := github.com/russlank/gitlab-backup-explorer
VERSION ?= $(or $(shell git describe --tags --always --dirty 2>/dev/null),dev)
COMMIT  ?= $(or $(shell git rev-parse --verify -q HEAD 2>/dev/null),unknown)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -X $(MODULE)/internal/buildinfo.Version=$(VERSION) \
           -X $(MODULE)/internal/buildinfo.Commit=$(COMMIT) \
           -X $(MODULE)/internal/buildinfo.Date=$(DATE)

.PHONY: all fmt vet test race build dist gates gates-offline fuzz clean

all: gates build

fmt:
	gofmt -w .

vet:
	go vet ./...

test:
	go test -count=1 ./...

race:
	CGO_ENABLED=1 go test -count=1 -race ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/glbe ./cmd/glbe

dist:
	VERSION=$(VERSION) COMMIT=$(COMMIT) DATE=$(DATE) ci/dist.sh

gates:
	ci/gates.sh

gates-offline:
	ci/gates.sh --no-network

fuzz:
	ci/fuzz.sh $(or $(FUZZTIME),30s)

clean:
	rm -rf bin dist
