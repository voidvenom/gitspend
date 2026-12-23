BINARY := gitspend
PKG := ./cmd/gitspend
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
DATE ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
LDFLAGS := -s -w -X github.com/voidvenom/gitspend/internal/cli.Version=$(VERSION) -X github.com/voidvenom/gitspend/internal/cli.Commit=$(COMMIT) -X github.com/voidvenom/gitspend/internal/cli.Date=$(DATE)

GOLANGCI_LINT ?= $(shell command -v golangci-lint 2>/dev/null || echo golangci-lint)
GOPLS ?= $(shell command -v gopls 2>/dev/null || echo gopls)

.PHONY: all build test run check lint lint-fix fmt gopls-check sync-pricing security-trivy verify tidy clean

all: build

.PHONY: site
site:
	go run scripts/build-dashboard-demo.go
	python3 -B scripts/build-site.py

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) $(PKG)

test:
	CGO_ENABLED=0 go test -v ./...

run: build
	./$(BINARY) scan --days 30

check:
	CGO_ENABLED=0 go vet ./...
	CGO_ENABLED=0 go test -count=1 ./...
	CGO_ENABLED=1 go test -race -count=1 ./...

lint:
	$(GOLANGCI_LINT) run ./...

lint-fix:
	$(GOLANGCI_LINT) run --fix ./...

fmt:
	$(GOLANGCI_LINT) fmt ./...

gopls-check:
	$(GOPLS) check $$(find cmd internal -type f -name '*.go' | sort)

sync-pricing:
	go run ./cmd/gitspend pricing sync --out internal/pricing/catalog.json

security-trivy:
	mkdir -p .security-reports
	trivy fs --scanners vuln,secret,misconfig --skip-dirs .git,.planning,.security-reports --format json --output .security-reports/trivy-gitspend.json .
	trivy fs --scanners vuln,secret,misconfig --skip-dirs .git,.planning,.security-reports --format table .

verify: check lint gopls-check build

tidy:
	go mod tidy

clean:
	rm -f $(BINARY) coverage.out
	rm -rf dist
