GO ?= go
COVER ?= coverage.txt

.PHONY: all build test test-race vet lint bench fuzz examples docs clean

all: build test

build:
	$(GO) build ./...

test:
	$(GO) test ./...

test-race:
	$(GO) test -race -covermode=atomic -coverprofile=$(COVER) ./...
	@$(GO) tool cover -func=$(COVER) | tail -1

vet:
	$(GO) vet ./...

lint:
	golangci-lint run

bench:
	$(GO) test -run='^$$' -bench=. -benchmem ./...

fuzz:
	@if $(GO) test -list '^Fuzz' ./... 2>/dev/null | grep -q '^Fuzz'; then \
		$(GO) test -run='^$$' -fuzz=Fuzz -fuzztime=$${FUZZTIME:-30s} ./...; \
	else \
		echo "no fuzz targets yet"; \
	fi

examples:
	@if [ -d examples ]; then $(GO) build ./examples/...; else echo "no examples yet"; fi

docs:
	@echo "https://pkg.go.dev/$$($(GO) list -m)"

clean:
	$(GO) clean ./...
	rm -f $(COVER)
