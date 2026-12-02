GO ?= go
COVER ?= coverage.txt
BENCH_BASELINE ?= scripts/bench-baseline.txt

# Every shipped example and debugging CLI: `make examples` builds all of them
# (issues #39, #40).
EXAMPLES ?= ./examples/104-pair ./examples/101-pair ./examples/redundancy ./examples/capture ./examples/sdk-master ./examples/sdk-outstation ./examples/extension-frame
COMMANDS ?= ./cmd/iec104 ./cmd/replay

.PHONY: all build test test-race vet lint cover-gate bench bench-gate fuzz examples docs site serve-docs assets interop clean

all: build test

build:
	$(GO) build ./...

test:
	$(GO) test ./...

test-race:
	$(GO) test -race -covermode=atomic -coverprofile=$(COVER) ./...
	@$(GO) tool cover -func=$(COVER) | tail -1

# The cross-stack contract checks on their own. They run in the default suite
# too; this target is for reading them without the rest of e2e.
interop:
	$(GO) test ./e2e -run Interop -v

vet:
	$(GO) vet ./...

lint:
	golangci-lint run

# Per-package coverage gate: 80 % for the library packages, 90 % for the state
# machines, exemptions and their reasons inside the script (issue #35).
cover-gate:
	scripts/coverage-gate.sh -o $(COVER)

bench:
	$(GO) test -run='^$$' -bench=. -benchmem ./...

# Performance gate against the committed baseline (issue #36). Locally it fails
# on a regression; in CI it is warn-only until the F12.3 rollout ends.
bench-gate:
	scripts/bench-gate.sh -b $(BENCH_BASELINE)

fuzz:
	@for pkg in apci ft12 iec; do \
		echo "=== $$pkg ==="; \
		$(GO) test -run='^$$' -fuzz=Fuzz -fuzztime=$${FUZZTIME:-30s} ./$$pkg || exit 1; \
	done

examples:
	@if [ -d examples ]; then $(GO) build $(EXAMPLES) $(COMMANDS); else echo "no examples yet"; fi

docs:
	@echo "https://pkg.go.dev/$$($(GO) list -m)"

# The documentation site. `pip install -r requirements-docs.txt` first (or point
# MKDOCS at a virtualenv's binary); a warning fails the build, as it does in CI.
MKDOCS ?= mkdocs
site:
	$(MKDOCS) build --strict

serve-docs:
	$(MKDOCS) serve

# Regenerate the repository artwork from tools/banner. Needs rsvg-convert.
assets:
	rsvg-convert -w 2560 -h 1280 tools/banner/banner.svg -o .github/assets/banner.png
	rsvg-convert -w 1280 -h 640 tools/banner/social-preview.svg -o .github/assets/social-preview.png
	rsvg-convert -w 512 -h 512 docs/assets/mark.svg -o .github/assets/icon.png

clean:
	$(GO) clean ./...
	rm -f $(COVER)
