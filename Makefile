.PHONY: build dist check test check-compose integration demo demo-down

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD = go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)"

build:
	CGO_ENABLED=0 $(BUILD) -o bin/twice ./cmd/twice

dist:
	@set -e; for os in linux darwin; do for arch in amd64 arm64; do \
		echo "Building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(BUILD) -o dist/twice-$$os-$$arch ./cmd/twice; \
	done; done
	sed 's|/releases/latest/download|/releases/download/$(VERSION)|' install.sh > dist/install.sh
	cd dist && shasum -a 256 twice-* install.sh > checksums.txt

check: test
	sh scripts/test-install.sh
	go vet ./...
	@files=$$(gofmt -l .) || exit 1; \
	if [ -n "$$files" ]; then echo "Run gofmt on $$files"; exit 1; fi

test:
	go test ./...

check-compose:
	go test -tags=compose -count=1 -v ./examples

integration:
	go test -tags=integration -count=1 -v -timeout=12m ./integration

demo: build
	bin/twice --config examples/twice.yaml

demo-down:
	@set -e; for env in production staging; do \
		docker compose -p shop-$$env -f examples/shop/compose.yaml \
			-f examples/shop/$$env/compose.yaml down; \
	done
