PREFIX ?= $(HOME)/.local
BIN := $(PREFIX)/bin
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0

.PHONY: build test lint install demo

build:
	go build -o cairn ./cmd/cairn

test:
	go test ./...

lint:
	$(GOLANGCI_LINT) run ./...

install:
	mkdir -p $(BIN)
	go build -o $(BIN)/cairn ./cmd/cairn

# docs/demo.webp, from docs/demo/demo.html: needs Google Chrome, node and img2webp.
# Lossless, since lossy sub-frame blending leaves ghost text.
demo:
	cd docs/demo && node grab.mjs "$$PWD" 20 23 && img2webp -loop 0 -d 50 -lossless -q 75 -m 4 frames/f*.png -o ../demo.webp; rm -rf frames chrome
