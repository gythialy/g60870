<p align="center"><img src=".github/assets/banner.png" alt="g60870 — IEC 60870-5-101 and -104 in one Go library" width="100%"></p>

**English** | [简体中文](README.zh-CN.md)

One Go module for IEC 60870-5-101 and -104: controlling and controlled stations on a
shared application layer, the two protocols differing only in the link.

[![CI](https://github.com/gythialy/g60870/actions/workflows/ci.yaml/badge.svg)](https://github.com/gythialy/g60870/actions/workflows/ci.yaml)
[![Go Reference](https://pkg.go.dev/badge/github.com/gythialy/g60870.svg)](https://pkg.go.dev/github.com/gythialy/g60870)
[![Release](https://img.shields.io/github/v/tag/gythialy/g60870?label=release)](https://github.com/gythialy/g60870/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

> **Pre-1.0.** The API changes between minor releases, and nothing here should drive a
> production SCADA system yet. [v0.2.1](https://github.com/gythialy/g60870/releases/tag/v0.2.1)
> is the latest tag; what changed is in [CHANGELOG.md](CHANGELOG.md).

## What it does

- **Run a master** — STARTDT, station interrogation, clock sync, select/execute/terminate,
  parameter read and write, file transfer.
- **Run an outstation** — point store, group interrogation, SOE priority queue, telecontrol
  state machine, clock policy, file provider.
- **Stay up** — two planes, one active, cold or warm standby, probe-based failover with
  re-interrogation.
- **See the wire** — non-blocking capture into a bounded ring, rotated records, replay
  through the same decoders.
- **Talk to other stacks** — both spellings of the system address on decode; lib60870 on
  encode, go-iecp5 with `EncodeOptions{SystemIOA: true}`.
- **Trust the numbers** — committed allocation baseline, coverage floors and a race-tested
  suite in CI.

## Install

```bash
go get github.com/gythialy/g60870
```

```go
m, err := sdk.NewMaster(ctx, "192.0.2.10:2404", sdk.MasterOptions{
    Profile: profile.DL5104,
    CA:      1,
})
if err != nil {
    return err
}
return m.Start(ctx) // STARTDT, interrogation, clock sync
```

## Documentation

The docs are a site in English and Chinese: **https://gythialy.github.io/g60870/**

| | |
| --- | --- |
| [SDK guide](https://gythialy.github.io/g60870/sdk-usage/) | Master, outstation, points, commands, files, escape hatches |
| [Architecture](https://gythialy.github.io/g60870/design/architecture/) | Layers, state machines, error model, concurrency |
| [Interoperability](https://gythialy.github.io/g60870/design/interop-testing/) | What lib60870 and go-iecp5 expect, and where they differ |
| [Performance](https://gythialy.github.io/g60870/design/performance-baseline/) | Allocations per frame, the baseline, the gate |
| [Feature breakdown](https://gythialy.github.io/g60870/product/feature-breakdown/) | Every capability, its issue and its acceptance |
| [Development](https://gythialy.github.io/g60870/development/) | Build, test, lint, the gates before a commit |

API reference: [pkg.go.dev/github.com/gythialy/g60870](https://pkg.go.dev/github.com/gythialy/g60870).

## License

MIT. See [LICENSE](LICENSE).
