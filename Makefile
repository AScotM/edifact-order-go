GO ?= go
BINARY ?= edifact-order

.PHONY: all build test vet fmt clean
all: build

build:
	$(GO) build -o $(BINARY) .

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -w *.go

clean:
	rm -f $(BINARY)
