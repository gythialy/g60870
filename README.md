# g60870

<img src="docs/assets/banner.svg" alt="g60870 — IEC 60870-5-101/-104 in Go" width="100%">

**English** | [简体中文](README.zh-CN.md)

[![CI](https://github.com/gythialy/g60870/actions/workflows/ci.yaml/badge.svg)](https://github.com/gythialy/g60870/actions/workflows/ci.yaml)
[![Go Reference](https://pkg.go.dev/badge/github.com/gythialy/g60870.svg)](https://pkg.go.dev/github.com/gythialy/g60870)
[![Go Version](https://img.shields.io/badge/go-1.26-blue.svg)](https://go.dev/)
[![Coverage](https://img.shields.io/badge/coverage-90%25-brightgreen.svg)](#)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

> **⚠️ Experimental — work in progress.**
> There is no usable release yet. The API will change without notice, and nothing here
> should be connected to a production SCADA system.
>
> **Status:** pre-release; v0.2.1 is the latest tag — what is in it, what changed and what
> is still missing is listed in [CHANGELOG.md](CHANGELOG.md).

A pure-Go implementation of the IEC 60870-5-101 and IEC 60870-5-104 telecontrol
protocols, for both controlling stations (master) and controlled stations (outstation).

It follows the standards and the Chinese grid profiles (DL/T 634.5101-2002,
DL/T 634.5104-2002 and the CSG implementation guidelines), and shares one application
layer between both protocols.

## Features

**IEC 60870-5-104**
- I/S/U frames, 15-bit sequence numbers, k/w windows
- t1/t2/t3 timers, STARTDT/STOPDT/TESTFR
- Configurable strict/lenient handling of sequence gaps and unknown type IDs
- TLS, including client certificate authentication

**IEC 60870-5-101**
- FT1.2 framing: single character, fixed and variable frames, MOD 256 checksum
- Balanced and unbalanced transmission, selected by configuration
- FCB/FCV duplicate detection and retransmission, class 1 / class 2 data, ACD/DFC
- Multi-drop polling over one line, one logical link per station address
- Any `io.ReadWriter` as the line, plus a pseudo-terminal simulator
  (`transport/serial.Sim`) so 101 runs without hardware; a serial-port driver and a
  raw-TCP serial gateway are not implemented yet

**Application layer**
- Type IDs 1–127, private and extension types 128–255 with a registration hook
- CP16Time2a, CP24Time2a and CP56Time2a time tags
- Configurable COT/CA/IOA field lengths for regional profiles

**Station layer**
- Point store with interrogation-group membership and change notification
- Station and group interrogation, SQ=1 packing
- Change detection and SOE upload with a weighted priority queue
- Telecontrol: select / execute / terminate with timeouts and negative confirmations
- Clock synchronisation with accept or record-only policies

**Operations**
- Dual-network redundancy: two planes, one active, probe without data transfer,
  re-interrogation after failover
- Non-blocking frame capture: bounded ring, rotating record files, replay
- Structured logging in the 104 session (`log/slog`), frame trace and counters
- Profiles for IEC and Chinese grid defaults, every value overridable

## Install

```bash
go get github.com/gythialy/g60870
```

Not yet published as a usable module — the import path above is the intended one.

## Usage

The snippets below show the intended API shape. They do not compile against the current
tree yet.

**IEC 104 master**

```go
conn, err := apci.Dial(ctx, "192.0.2.10:2404", apci.Options{Profile: profile.DL5104})
if err != nil {
    return err
}
defer conn.Close()

m := station.NewMaster(conn, station.Options{Profile: profile.DL5104})
m.OnASDU(func(a *iec.ASDU) { log.Printf("%s CA=%d objects=%d", a.Type, a.CA, len(a.Objects)) })

// STARTDT, station interrogation, clock sync, in that order.
if err := m.Start(ctx); err != nil {
    return err
}

// Select, then execute.
if err := m.Select(ctx, 1, 0x6001, iec.SingleCommand{On: true}); err != nil {
    return err
}
return m.Execute(ctx, 1, 0x6001, iec.SingleCommand{On: true})
```

**IEC 101 outstation**

```go
bus, err := ft12.Open("/dev/ttyUSB0", ft12.Options{
    Baud: 9600, Parity: ft12.Even, Mode: profile.Unbalanced,
})
if err != nil {
    return err
}

o := station.NewOutstation(bus.Addr(1), station.Options{Profile: profile.DL5101})
o.SetPoint(0x0001, iec.SinglePoint{Val: true})   // triggers a COT 3 change
return o.Run(ctx)
```

**Without hardware**

```go
// A pseudo-terminal pair stands in for a serial line, so link reset, polling and
// frame-gap timing are all exercised in tests and examples.
pair := serial.Sim()
primary := ft12.New(pair.A, ft12.Options{Baud: 9600, Mode: profile.Unbalanced})
secondary := ft12.New(pair.B, ft12.Options{Baud: 9600, Mode: profile.Unbalanced})
```

**Frame capture**

```go
rec, err := capture.New(capture.Options{
    Path:     "/var/log/g60870",
    MaxSize:  100 << 20,
    Rotate:   time.Hour,
    Capacity: 8192,
})
if err != nil {
    return err
}
defer rec.Close()

conn, err := apci.Dial(ctx, addr, apci.Options{Profile: profile.DL5104, Recorder: rec})
```

Recording runs on its own goroutine behind a bounded ring: a slow disk drops records and
increments a counter, it never slows the link.

## Demo

Run the full gate locally (build, vet, tests, race detector, coverage gate, lint,
bench gate, fuzz):

```bash
make all && make test-race && make cover-gate && make lint && make bench-gate && FUZZTIME=10s make fuzz && make examples
```

A short capture/replay round-trip (no hardware needed) using the pseudo-terminal
simulator:

```bash
go test ./ft12/... -run TestBus -v
```

## Documentation

- [Architecture](docs/design/architecture.md) — layering, design decisions, concurrency
  model, protocol specifics, testing approach, performance budgets.
- [SDK usage](docs/sdk-usage.md) — master, outstation, escape hatches, field lengths.
- [Development guide](docs/development.md) — build, test, coverage floors, benchmarks.
- [Extension frames](docs/design/extension-frames.md) — private types, codecs, SDK hooks.

## Licence

MIT. See [LICENSE](LICENSE).
