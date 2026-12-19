VERSION := $(shell date -u +%Y%m%d-%H%M%S)
COMMIT := $(shell git rev-parse HEAD 2>/dev/null)
GO_BUILD = CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)"

.PHONY: build dev test web-build artifacts

build: web-build
	$(GO_BUILD) -o dist/anycast ./cmd/anycast
	test "$$(./dist/anycast --version)" = "$(VERSION)"

dev: web-build
	go run ./cmd/anycast

test: web-build
	pnpm --dir web test
	go vet ./...
	go test -race ./...

web-build:
	pnpm --dir web install --frozen-lockfile
	pnpm --dir web build

artifacts: web-build
	@set -e; for target in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do \
		echo "Building anycast-$(VERSION)-$$target"; \
		GOOS=$${target%-*} GOARCH=$${target#*-} $(GO_BUILD) -o dist/$$target/anycast ./cmd/anycast; \
		tar -czf dist/anycast-$(VERSION)-$$target.tar.gz -C dist/$$target anycast; \
	done
