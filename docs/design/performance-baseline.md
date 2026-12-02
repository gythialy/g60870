# Performance baseline (codec hot paths)

> **Status:** committed baseline for F12.1, used as the reference of the F12.3
> regression gate. Re-run the command in §1 and update this file in the same
> change as the code, so a review sees the delta next to the change that caused
> it.

Scope: the IEC 104 codec hot paths — ASDU encode/decode in `iec` and APCI frame
encode/parse in `apci`. Budgets come from
[`architecture.md`](./architecture.md) §15; the open question about decoding
allocation is recorded in §5.5 and the gate wording in F12.1 of
[`feature-breakdown.md`](../product/feature-breakdown.md).

The FT1.2 codec, the per-type encode matrix, the capture tap and the end-to-end
numbers of F12.2 are **not** in this file; they get their own baseline.

---

## 1. How these numbers were produced

```sh
go test ./iec/ ./apci/ -run XXX -bench . -benchmem -count=3
```

The values below are the **median of the three runs** for that benchmark; B/op
and allocs/op are identical across runs. `-run XXX` keeps tests out of the
measurement, `-benchmem` reports allocation, `-count=3` damps scheduler noise.

| Item | Value |
| --- | --- |
| Go version | `go1.27.4 darwin/arm64` (`go` directive in `go.mod`: 1.26) |
| CPU | Apple M5 Pro, `GOMAXPROCS` 18 |
| Library dependencies | standard library only |

Measurement rules:

- The main loop is `for b.Loop()`, so setup is excluded and the body cannot be
  optimised away; every benchmark calls `b.ReportAllocs()`.
- The `AppendTo` and `DecodeInto` families reuse a buffer allocated before the
  loop — that is the path a session takes when it writes into, and reads into,
  its own frame buffers.
- The convenience families (`Encode`, `Decode`, and the APCI `Encode`) let the
  result escape, because that is what a caller who keeps the bytes pays. A
  benchmark that drops the result lets the compiler stack-allocate it and
  reports a cost nobody pays.
- The `127` cases are the protocol's object maximum (`maxObjects`). With 3-byte
  IOAs such an ASDU is 514 bytes, above the 249-byte ASDU an APCI I frame can
  carry, so these two lines measure the codec at the object limit rather than a
  realistic frame. The `127-sq` case (136 bytes) is realistic.
- ASDU shape: `M_SP_NA_1`, cause `spontaneous`, CA 1, header 2/2/3
  (`iec.IEC104Fields`). I frame payload: 64 bytes.

## 2. `iec` — ASDU encode and decode

```text
BenchmarkAppendTo/single-18     18.70 ns/op    24 B/op     1 allocs/op
BenchmarkAppendTo/127-sq-18    483.4  ns/op    24 B/op     1 allocs/op
BenchmarkAppendTo/127-18       582.4  ns/op    24 B/op     1 allocs/op
BenchmarkEncode/single-18       60.29 ns/op   280 B/op     2 allocs/op
BenchmarkEncode/127-sq-18      512.1  ns/op   280 B/op     2 allocs/op
BenchmarkEncode/127-18         670.0  ns/op  1688 B/op     4 allocs/op
BenchmarkDecodeInto/single-18   29.70 ns/op    72 B/op     2 allocs/op
BenchmarkDecodeInto/127-sq-18   1135  ns/op  3096 B/op   128 allocs/op
BenchmarkDecodeInto/127-18      1387  ns/op  3096 B/op   128 allocs/op
BenchmarkDecode/single-18       32.62 ns/op    88 B/op     3 allocs/op
BenchmarkDecode/127-sq-18       1289  ns/op  5144 B/op   129 allocs/op
BenchmarkDecode/127-18          1525  ns/op  5144 B/op   129 allocs/op
```

| Benchmark | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| `AppendTo/single` | 18.70 | 24 | 1 |
| `AppendTo/127-sq` | 483.4 | 24 | 1 |
| `AppendTo/127` | 582.4 | 24 | 1 |
| `Encode/single` | 60.29 | 280 | 2 |
| `Encode/127-sq` | 512.1 | 280 | 2 |
| `Encode/127` | 670.0 | 1688 | 4 |
| `DecodeInto/single` | 29.70 | 72 | 2 |
| `DecodeInto/127-sq` | 1135 | 3096 | 128 |
| `DecodeInto/127` | 1387 | 3096 | 128 |
| `Decode/single` | 32.62 | 88 | 3 |
| `Decode/127-sq` | 1289 | 5144 | 129 |
| `Decode/127` | 1525 | 5144 | 129 |

## 3. `apci` — frame parse and encode

```text
BenchmarkParse/I-18         3.466 ns/op     0 B/op   0 allocs/op
BenchmarkParse/S-18         3.224 ns/op     0 B/op   0 allocs/op
BenchmarkParse/U-18         3.200 ns/op     0 B/op   0 allocs/op
BenchmarkAppendTo/I-18      4.159 ns/op     0 B/op   0 allocs/op
BenchmarkAppendTo/S-18      2.439 ns/op     0 B/op   0 allocs/op
BenchmarkAppendTo/U-18      2.521 ns/op     0 B/op   0 allocs/op
BenchmarkEncode/I-18       78.03  ns/op   256 B/op   1 allocs/op
BenchmarkEncode/S-18       74.86  ns/op   256 B/op   1 allocs/op
BenchmarkEncode/U-18       78.08  ns/op   256 B/op   1 allocs/op
```

| Benchmark | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| `Parse/I` | 3.466 | 0 | 0 |
| `Parse/S` | 3.224 | 0 | 0 |
| `Parse/U` | 3.200 | 0 | 0 |
| `AppendTo/I` | 4.159 | 0 | 0 |
| `AppendTo/S` | 2.439 | 0 | 0 |
| `AppendTo/U` | 2.521 | 0 | 0 |
| `Encode/I` | 78.03 | 256 | 1 |
| `Encode/S` | 74.86 | 256 | 1 |
| `Encode/U` | 78.08 | 256 | 1 |

The convenience `Encode` costs about 18× the buffer-reusing `AppendTo`, almost
all of it the 255-byte frame buffer `Frame.Encode` allocates
(`make([]byte, 0, 2+MaxLen)`, rounded to the 256-byte size class). Inside the
link writer, `AppendTo` is the path that runs.

## 4. The gate

Targets, from F12.1 as interpreted in `architecture.md` §5.5, and the status of
this baseline:

| Path | Gate | Measured | Status |
| --- | --- | --- | --- |
| ASDU encode, `AppendTo` with a caller buffer | 0 allocs | 1 alloc, 24 B | **fails** |
| ASDU decode, `DecodeInto` with a reused object buffer | 0 allocs | 2 + n allocs (48 B + 24 B per object) | **fails** |
| ASDU decode, convenience `Decode` | ≤ 1 alloc | 3 allocs for one object (2 + n for n objects) | **fails as written**, meets the "one boxed object per information object" reading |
| APCI frame parse, `Parse` | 0 allocs | 0 allocs | passes |
| APCI frame encode, `AppendTo` | 0 allocs | 0 allocs | passes |
| Single-object encode budget (§15) | ≤ 500 ns | 18.70 ns | passes |
| Frame codec budget (§15) | ≤ 200 ns | 3.2–4.2 ns | passes |

The gate is not met today, so it cannot be enforced yet — it is recorded here so
the regression gate has a reference point and the gap is visible instead of
assumed.

### 4.1 Where the allocations come from

Measured with `go tool pprof -sample_index=alloc_space` over
`-bench BenchmarkAppendTo/single` and `-bench BenchmarkDecodeInto/single`:

| Allocation | Bytes | Cause |
| --- | ---: | --- |
| `iec.NewEncoder` | 24 | `encodeValue`'s `*Encoder` escapes: the registry call `c.Encode(e, o)` (`asdu.go`) makes the parameter leak, so the encoder is heap allocated for every ASDU, including the built-in types that never reach that branch |
| `iec.NewDecoder` | 48 | the `*Decoder` cursor escapes `DecodeInto`/`Decode` and is heap allocated once per call |
| `iec.decodeValue` | 24 | one boxed `iec.Object` per information object — by design (D2), it is the price of the sealed interface, and the reason `DecodeInto` can only remove the *slice* and *header* allocation |
| convenience `Decode` | +16 (1 object), +2048 (127) | on top of `DecodeInto`: the object slice a call must allocate when the caller supplies no buffer, 16 B per interface slot. The returned `*ASDU` stays on the stack here; it escapes in a caller that keeps it, which these benchmarks do not force |

Two of these are fixable without touching the API: keeping the encoder on the
caller's stack (the escape is caused by one interface call, not by the encoder
layout) and the same for the decoder cursor. The per-object box is not, and §5.5
already rejects the object pool that would hide it.

## 5. CI policy (F12.3)

- **Warn first, block later.** For the first two releases the job reports and
  does not fail; after that a regression above the threshold fails the build.
  The switch is the `BENCH_GATE_BLOCKING` constant at the top of
  `.github/workflows/ci.yaml`: the benchmark job's verdict already reaches the
  aggregate `ci` job, so flipping that one value is the whole change. The
  evidence for keeping it at `0` and the precondition for flipping it are in the
  header of [`scripts/bench-gate.sh`](https://github.com/gythialy/g60870/blob/main/scripts/bench-gate.sh) (#48).
- The gate measures with `-benchtime=100x -count=10 -benchmem` after a discarded
  warm-up run, drops the first sample of every benchmark, and takes medians
  (never a single sample). The protocol is recorded in the baseline header and a
  baseline recorded under a different protocol is refused rather than compared.
- The time column is only enforced when the machine is the one that recorded the
  baseline *and* a calibration passes: two runs of the unchanged tree, whose
  largest per-benchmark difference is the noise floor, must agree to within half
  the budget. Otherwise the gate prints
  `time gate: skipped (measurement noise X% > budget/2)` and reports the delta
  without enforcing it. On the recording machine the floor is 17–132 % at a fixed
  100 iterations and 5.7–7.5 % at `-benchtime=100ms`, so a duration-based
  protocol and a re-recorded baseline are the next increment for the time column.
- Allocation counts are compared exactly, and are enforced on every machine: an
  allocs/op change is a regression even when ns/op is flat.
- A regression is reported by benchmark name with the delta; the threshold is
  20 %, the level at which `feature-breakdown.md` F12.3 requires the affected
  benchmark to be named.

## 6. Reproducing a comparison

```sh
# baseline (also regenerates §2 and §3)
go test ./iec/ ./apci/ -run XXX -bench . -benchmem -count=3

# one benchmark while iterating
go test ./iec/ -run XXX -bench 'AppendTo/single' -benchmem

# whole-tree sweep, as wired into the Makefile (bench target)
go test -run='^$' -bench=. -benchmem ./...
```

None of those is the gate's command. To reproduce what CI compares, or to
re-record the committed reference, use the gate itself (§5):

```sh
scripts/bench-gate.sh                     # what a review and CI run
scripts/bench-gate.sh --write-baseline    # re-record scripts/bench-baseline.txt
```

Numbers are only comparable on the same machine and Go version; a container or
a laptop with a different core count produces a different absolute level and
only within-run ratios are meaningful.

## Update 2026-12-01: encoder escape removed

The encoder escaped through the extension-registry call inside `encodeValue`,
which forced one heap allocation per frame. Registered types now take a separate
`appendRegistered` path, and `DecodeInto` has the matching `decodeRegistered`
split, so the hot path never hands a codec an indirect call.

| Benchmark | before | after |
| --- | --- | --- |
| `AppendTo/single` | 18.70 ns, 24 B, 1 alloc | **16.08 ns, 0 B, 0 alloc** |
| `AppendTo/127-sq` | 483.4 ns, 24 B, 1 alloc | **463.6 ns, 0 B, 0 alloc** |
| `AppendTo/127` | 582.4 ns, 24 B, 1 alloc | **465.5 ns, 0 B, 0 alloc** |
| `DecodeInto/single` | 29.70 ns, 72 B, 2 alloc | **21.76 ns, 24 B, 1 alloc** |
| `DecodeInto/127` | 1387 ns, 3096 B, 128 alloc | **1366 ns, 3048 B, 127 alloc** |
| `Decode/single` | 32.62 ns, 88 B, 3 alloc | **24.33 ns, 40 B, 2 alloc** |

Gate status: encode is met. DecodeInto still allocates one object per object,
because `[]Object` stores an interface value and every concrete object is boxed.
Removing it needs caller-provided typed storage: an `Arena` with one slice per
object type, reserved from the declared object count before decoding so the
pointers stay valid. That is the next increment; the measurement above is the
current truth, not an estimate.

## Update 2026-12-01: arena decode, zero allocation (#30)

The increment promised above is in. `iec.Arena` holds one slice per concrete
object type; `DecodeArena(dst, buf, ar, b, fl)` reserves the arena from the object
count the frame declares and decodes into it, and the per-type accessor in
`decodeValue` either `put`s the value into the arena slice or, with a nil arena,
boxes it on the heap. `DecodeInto` keeps its signature and its allocation profile:
it calls `DecodeArena` with a nil arena.

```sh
go test ./iec/ -run XXX -bench 'DecodeInto|Decode$|DecodeArena' -benchmem -count=5
```

Medians of the five runs, Apple M5 Pro, `go1.27.4 darwin/arm64`:

| Benchmark | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| `DecodeArena/single` | 17.68 | **0** | **0** |
| `DecodeArena/single-sq` | 18.27 | **0** | **0** |
| `DecodeArena/127-sq` | 687.2 | **0** | **0** |
| `DecodeArena/127` | 928.0 | **0** | **0** |

The same frames through the allocating path, from the same run:

| Shape | `DecodeInto` (allocating) | `DecodeArena` | Speed-up |
| --- | --- | --- | ---: |
| single | 22.49 ns, 24 B, 1 alloc | 17.68 ns, 0 B, 0 alloc | 1.27× |
| 127-sq | 1223 ns, 3048 B, 127 allocs | 687.2 ns, 0 B, 0 alloc | 1.78× |
| 127 | 1411 ns, 3048 B, 127 allocs | 928.0 ns, 0 B, 0 alloc | 1.52× |

### Gate status

| Path | Gate | Measured | Status |
| --- | --- | --- | --- |
| ASDU decode, `DecodeArena` with a reserved arena and object buffer | 0 allocs | 0 allocs, 0 B, every shape | **passes** |
| ASDU decode, `DecodeInto` with a reused object buffer | 0 allocs | 1 alloc, 24 B per object | documented as the allocating convenience path, unchanged by this increment |
| ASDU decode, convenience `Decode` | ≤ 1 alloc per object | 2 + n allocs | unchanged |

The decode gate of §4 is met for `DecodeArena`. Two checks hold it in place
rather than reporting it: `BenchmarkDecodeArena` fails when
`testing.AllocsPerRun` disagrees with the reported zero after its loop, and
`TestDecodeArenaIsAllocationFree` asserts the same in the unit-test run, so a
compiler change that starts escaping an object fails CI instead of quietly
widening the number.

### What the zero covers, and what it does not

- Covered: the object struct itself, the object slice (`buf` is reused) and the
  decoder cursor.
- Not covered: a **time tag**. `SinglePoint`, `DoublePoint`, `StepPosition`,
  `Bitstring32`, `Normalized`, `Scaled`, `Float`, `Counter` and
  `ProtectionEvent` carry a `*CP56Time2a` that is still boxed per object, so the
  `_TA_1`/`_TB_1`/`_TC_1` types cost one allocation per object on both paths.
  Giving the arena a tag slice is the next increment; it needs a second slot per
  object type in the same call, which is a design decision, not a rename.
- Not covered: the `File` and `Raw` payload copy (it is the only copy of the
  payload, so it stays), a registered extension type decoded through its codec,
  and the first decode into an arena, which reserves it.

### Cost on the allocating path

`DecodeInto` keeps its allocation counts and bytes exactly, but its wall clock
moved on the 127-object shapes. Against the same benchmarks built from the
preceding commit and measured in the same session: `DecodeInto/127-sq` 1104 →
1223 ns (+10.8 %), `Decode/127-sq` 1278 → 1351 ns (+5.7 %), `DecodeInto/127` 1394
→ 1411 ns (+1.2 %), `DecodeInto/single` 23.06 → 22.49 ns (−2.5 %). Both paths now
share one decode body with a nil-checked accessor per object; recovering the last
~10 % would mean a second copy of every composite literal in `decodeValue`, one
per path, which this change deliberately does not pay for. Reported by name as §5
requires; below the 20 % threshold.

### Lifetime rule

The returned ASDU points into the arena and into `buf`. The `Arena` must outlive
the ASDU, and calling `Reserve` for the same type again — or decoding into the
same arena again — invalidates the objects of the earlier result. Reserving for a
different type is safe and is what lets one arena hold several decoded ASDUs:
only that type's slice grows.

## Update 2026-12-01: the gate measures a different thing (#48)

`scripts/bench-baseline.txt` was re-recorded under the protocol #48 introduced —
`-benchtime=100x -count=10 -benchmem`, after a discarded warm-up run, first sample
of every benchmark dropped — so the file and the run it is compared against are
the same experiment. §1–§4 above, and every update before this one, are the record
of the earlier command (`-bench . -benchmem -count=3`, no warm-up, no calibration)
and are left as they were measured; the two are not interchangeable, which is why
the gate refuses a baseline whose header names a different protocol.

Unchanged tree, so every difference below is measurement. Medians of the nine
retained samples, same machine:

| Benchmark | earlier record | #48 protocol | difference |
| --- | ---: | ---: | ---: |
| `Parse/I` | 3.466 | 6.25 | +80 % |
| `Parse/S` | 3.224 | 6.66 | +107 % |
| `AppendTo/I` | 4.159 | 6.66 | +60 % |
| `AppendTo/single` | 16.08 | 15.00 | −6.7 % |
| `AppendTo/127-sq` | 463.6 | 503.8 | +8.7 % |
| `DecodeArena/single` | 17.68 | 57.09 | +223 % |
| `DecodeArena/127` | 928.0 | 989.6 | +6.6 % |
| `DecodeInto/single` | 22.49 | 64.17 | +185 % |
| `Decode/single` | 24.33 | 69.59 | +186 % |
| `Encode/I` | 78.03 | 114.6 | +47 % |

Three points, and none of them is a regression:

1. The allocation columns match exactly (0 for `AppendTo` and `DecodeArena`, 1 for
   `Encode/*`, 127/128 for the allocating decode paths), which is the part the
   gate enforces on every machine.
2. The percentages are largest where the benchmark is smallest, and that is the
   remaining problem rather than a property of the code: at 100 fixed iterations
   a 4 ns benchmark is measured over 400 ns, and two back-to-back runs of the same
   tree differed by 17–132 % on this machine (§5). The earlier record is not the
   same experiment: §1 leaves the benchtime at Go's default, one second per
   sample, which is quiet but is not what the gate ever ran — the gate ran 200
   iterations over 5 samples and reported false regressions instead of a noise
   floor. A fixed iteration count is kept because it makes two runs the same
   amount of work, and the calibration is what keeps it honest.
3. A duration-based benchtime fixes it. The same pair of runs with
   `-benchtime=100ms` measured a 7.5 % noise floor (5.7 % on another attempt) and
   the gate's time column went active and passed, which is the increment recorded
   in §5 as the next one.
