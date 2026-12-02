GO ?= go

.PHONY: build test race vet bench clean

build:
	$(GO) build ./...

test:
	$(GO) test ./...

race:
	$(GO) test ./... -race -count=1

vet:
	$(GO) vet ./...

bench:
	$(GO) run ./cmd/chronodb bench local --storage.path /tmp/chronodb-bench --series 500 --samples 1000000 --procs 2

clean:
	rm -rf bin
