# Development guide (g60870)

**English** | [简体中文](development.zh-CN.md)

## Prerequisites

- Go 1.26 (`go.mod` pins it).
- golangci-lint v2 (must match `GOLANGCI_LINT_VERSION` in `.github/workflows/lint.yaml`).
- gofumpt (pinned version in CI).

## Build and test

```bash
make build          # go build ./...
make test           # go test ./...
make test-race      # race detector + coverage profile
make cover-gate     # per-package coverage floors
make lint           # golangci-lint
make vet            # go vet ./...
make examples       # build all examples and CLIs
make bench          # run benchmarks
make bench-gate     # compare against scripts/bench-baseline.txt
FUZZTIME=10s make fuzz  # fuzz apci/ft12/iec
```

## Full gate (run before PR)

```bash
make build && make test-race && make cover-gate && make lint && make bench-gate && FUZZTIME=10s make fuzz && make examples
```

## Module layout

See `docs/design/architecture.md` §4.

## Coding rules

- Comment only the *why*.
- Format + lint green before commit (`--no-verify` does not count).
- New branches based on fetched latest default branch.
- Commit messages: diff-style, ≤72 chars, no period, English.

## Coverage floors

| Package | Minimum |
| --- | --- |
| iec, link, profile, capture, redundancy, transport/* | 80% |
| apci, ft12, station | 90% |

## Performance baseline

`scripts/bench-baseline.txt` is the committed baseline. Re-record with
`scripts/bench-gate.sh --write-baseline` after an intentional, reviewed change.