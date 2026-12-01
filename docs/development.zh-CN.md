# 开发指南（g60870）

[English](development.md) | **简体中文**

## 前置条件

- Go 1.26（`go.mod` 已固定）。
- golangci-lint v2（必须与 `.github/workflows/lint.yaml` 里的
  `GOLANGCI_LINT_VERSION` 一致）。
- gofumpt（CI 中固定版本）。

## 构建与测试

```bash
make build          # go build ./...
make test           # go test ./...
make test-race      # 竞态检测 + 覆盖率 profile
make cover-gate     # 按包覆盖率下限
make lint           # golangci-lint
make vet            # go vet ./...
make examples       # 构建所有示例和 CLI
make bench          # 跑基准
make bench-gate     # 与 scripts/bench-baseline.txt 对比
FUZZTIME=10s make fuzz  # 对 apci/ft12/iec 做模糊测试
```

## 完整门禁（提 PR 前）

```bash
make build && make test-race && make cover-gate && make lint && make bench-gate && FUZZTIME=10s make fuzz && make examples
```

## 模块布局

见 `docs/design/architecture.md` 第 4 节。

## 编码规则

- 注释只写 *为什么*。
- 提交前 format + lint 必须绿（`--no-verify` 不算绿）。
- 新分支基于 fetch 后的最新默认分支。
- 提交信息用 diff 腔，≤72 字符，无句号，英文。

## 覆盖率下限

| 包 | 下限 |
| --- | --- |
| iec、link、profile、capture、redundancy、transport/* | 80% |
| apci、ft12、station | 90% |

## 性能基线

`scripts/bench-baseline.txt` 是提交在仓库里的基线。有意且经过 review 的改动后，
用 `scripts/bench-gate.sh --write-baseline` 重新记录。
