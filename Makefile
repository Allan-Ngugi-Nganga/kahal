GO ?= go
BIN_DIR ?= bin

.PHONY: build test race bench lint vet clean

build:
	mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/kahal ./cmd/kahal
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w" -o $(BIN_DIR)/kahal-bench ./cmd/kahal-bench

test:
	$(GO) test ./...

race:
	$(GO) test -race ./...

bench:
	$(GO) test -bench=. -benchmem ./...

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && echo "gofmt needed" && exit 1)
	$(GO) vet ./...

vet:
	$(GO) vet ./...

clean:
	rm -rf $(BIN_DIR)
