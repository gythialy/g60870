# go60870 feature breakdown

> **Status: experimental / work in progress.**
> Nothing in this repository is production-ready. Feature IDs below are the
> delivery contract; implementation phases are tracked in section 4.

Scope: a pure-Go IEC 60870-5-101 / IEC 60870-5-104 protocol stack (MIT).
Design is driven by IEC 60870-5-1/-2/-3/-4/-5, IEC 60870-5-104:2000,
DL/T 634.5101-2002, DL/T 634.5104-2002 and the CSG (南方电网) implementation
guidelines. No code is derived from j60870 or any other GPL implementation.

## 1. Core scenarios

| Role | Job to be done | Success criterion |
| ---- | -------------- | ----------------- |
| Go application developer (master side) | Embed a 104 master into a collection service and talk to a third-party outstation | Connect → interrogate → receive data → send a command in ≤ 30 lines |
| Go application developer (101 field) | Attach to legacy RTUs over serial or a serial gateway | Only profile and serial parameters change; business code stays the same |
| Device vendor (outstation side) | Build an RTU that answers interrogation and executes commands automatically | Fill in a point table and it answers; no command state machine of your own |
| Field engineer | Verify link, point table and telecommand from the shell | One command shows frame-level traffic and the reason for a failure |
| Library maintainer | Add private/local extension types or a custom transport | No core edits required |
| Integration test | Validate protocol behaviour without real hardware | In-process master ↔ outstation with a controllable clock |

## 2. Atomic features

### F1 Application layer codec [MVP]

**F1.1 ASDU data unit identifier**
- Input → behaviour → output: byte stream ↔ TypeID, VSQ (SQ + N), COT (reason + PN + Test), optional OA, CA (1/2 bytes).
- Acceptance: given the standard interrogation frame `64 01 06 00 01 00 00 00 00 14`, when decoded, then Type=100, Cause=ACT, CA=1, OA=0, one object.
- Depends on: F2. Non-happy: short frame / unknown COT / N inconsistent with payload → `ProtocolError`, never silently truncated.

**F1.2 Monitor direction types (1–21, 30–40)**
- Input → behaviour → output: single/double point, step position, 32-bit string, normalized, scaled, short float, integrated totals, protection events, status-and-change detection; optional CP24/CP56 time tag.
- Acceptance: given one golden byte vector per TypeID, when decoded then re-encoded, then bytes are identical.
- Depends on: F1.1, F1.5. Non-happy: N mismatched with object count, quality bits out of range.

**F1.3 Control direction types (45–64)**
- Input → behaviour → output: single/double/regulating-step commands, three setpoint variants, bitstring command; S/E (select/execute) and QU qualifier.
- Acceptance: given C_SC_NA_1 with S/E=1, when encoded, then S/E occupies bit 8 and QU occupies bits 1–7.
- Depends on: F1.1. Non-happy: command type with SQ=1 or more than one object → rejected.

**F1.4 System / parameter / file types (70, 100–107, 110–113, 120–127)**

> Implementation note: file types 120–127 currently round-trip as an opaque
> payload after the IOA (byte-exact, but not field-typed). Field-level access is
> deferred; see the open question at the end of this document.
- Input → behaviour → output: end of initialization, station/group interrogation, counter interrogation, read, clock sync, test, reset process, delay acquisition, parameters, file transfer.
- Acceptance: given an F_FR_NA_1 + F_SG_NA_1 sequence, when encoded then decoded, then name/section/checksum/segment fields round-trip exactly.
- Depends on: F1.1. Non-happy: file payload above the frame limit → error that states segmentation is required.

**F1.5 Time types CP16 / CP24 / CP56Time2a**
- Input → behaviour → output: ms + minute + hour (+DST) + day (+weekday) + month + year ↔ `time.Time`.
- Acceptance: given 2026-12-01 09:30:00.500 +08:00, when encoded then decoded, then ms/year/weekday/DST bit all match; given the invalid bit set, then `Valid=false` and no error.
- Depends on: none. Non-happy: century inference (`startOfCentury`), illegal month/minute → error instead of zeroing.

**F1.6 Sequence (SQ=1) handling**
- Input → behaviour → output: decode expands to consecutive IOAs while keeping `SQ`; encode validates address continuity and emits a sequence.
- Acceptance: given SQ=1 with N=8, when decoded then re-encoded, then bytes match; given non-consecutive addresses with SQ=true, then `ErrSequenceAddr`.
- Depends on: F1.1. Non-happy: N=0 with SQ=1, address wraparound.

**F1.7 Private and extension type registration**
- Input → behaviour → output: `Register(TypeID, Codec)` for 128–255; unregistered types decode to `RawObject{IOA, Data}`.
- Acceptance: given a registered TypeID=224 codec, when that type arrives, then a custom object is produced; when unregistered, then raw passthrough re-encodes byte-identically.
- Depends on: F1.1. Non-happy: duplicate registration, attempt to override a standard type (1–127) → rejected.

### F2 Field lengths and frame limits (configuration foundation) [MVP]
- Input → behaviour → output: `FieldLengths{COT,CA,IOA}` threaded through the whole codec; frame limit derived from profile and baud rate.
- Acceptance: given COTLen=1, when encoding an ASDU carrying OA, then `ErrFieldLength`; given 101 at 9600 bps, when building a 300-byte frame, then rejected with the 255-byte limit stated.
- Depends on: none. Non-happy: COT/CA not in {1,2}, IOA not in {1,2,3}, CA high byte non-zero when the profile forbids it.

### F3 IEC 104 link (`apci`)

**F3.1 APCI frame codec and resynchronisation** [MVP]
- Acceptance: given `68 04 07 00 00 00`, when decoded, then U/STARTDT_ACT; given 3 garbage bytes ahead of it, then the reader realigns and `Stats.Resync` increases by 3.
- Depends on: F5.1. Non-happy: length outside 4..253, illegal control field.

**F3.2 Sequence numbers and k/w windows** [MVP]
- Acceptance: given k=12, when 12 frames are outstanding, then the 13th `Send` blocks until an acknowledgement or context cancellation; given w=8 unconfirmed receptions, then an S frame is emitted immediately.
- Depends on: F3.1. Non-happy: sequence gap, wraparound, ack outside window → strict policy closes the link.

**F3.3 t1 / t2 / t3 timers** [MVP]
- Acceptance: given a controllable clock advanced 15 s without acknowledgement, when t1 expires, then the link goes down with `ErrTimeout`; given 20 s of idleness, then TESTFR ACT is sent and CON awaited within t1.
- Depends on: F5.1. Non-happy: lost TESTFR_CON, timer re-entrancy.

**F3.4 Start/stop and test state machine** [MVP]
- Acceptance: given the default STOPDT state, when `Send` is called before STARTDT, then `ErrStopped` and nothing is written; given STARTDT ACT, then CON is returned and the link enters Transfer.
- Depends on: F3.2. Non-happy: duplicate STARTDT, missing CON, I-frame while stopped.

**F3.5 Configurable error policy (strict / lenient)** [MVP]
- Acceptance: given `DropUnknown=false` and an unknown TypeID, then COT=44 negative confirmation is returned with the original object bytes; given `Strict=false` and a sequence gap, then it is logged and the link continues.
- Depends on: F3.1, F3.2. Non-happy: contradictory policy combination → rejected at construction.

**F3.6 TLS and mutual authentication** [P1]
- Acceptance: given a private CA and a client certificate, when dialling, then the handshake succeeds and `PeerVerified=true`; given no client certificate, then the server refuses with a specific reason.
- Depends on: F3.4. Non-happy: expired certificate, SNI mismatch, handshake timeout mapped onto t0.

### F4 IEC 101 link (`ft12`)

**F4.1 FT1.2 frame codec (single char / fixed / variable)** [P1]
- Acceptance: given `10 5A 01 5B 16`, when decoded, then it is a fixed frame with a valid checksum; given a broken checksum, then `ErrChecksum` and a counter increment.
- Depends on: F2. Non-happy: single character E5, length field inconsistent with payload, frame above the limit.

**F4.2 Unbalanced primary (reset / polling / FCB / retries)** [P1]
- Acceptance: given an unestablished link, when `Start` runs, then FC=0 is sent and the link becomes Up only after a FC=0 acknowledgement; given six unanswered attempts, then the station switches to "request link status" and is degraded.
- Depends on: F4.1. Non-happy: FCB not toggled, negative acknowledgement, silent secondary.

**F4.3 Unbalanced secondary (responses / two-level queues)** [P1]
- Acceptance: given a non-empty class-1 queue, when FC=11 arrives, then the response is FC=8 with ACD=1; given a full buffer, then DFC=1.
- Depends on: F4.1. Non-happy: duplicate frame (FCB unchanged) → repeat the previous response; buffer overflow.

**F4.4 Balanced mode, selected by configuration** [P1]
- Input → behaviour → output: `profile.Mode` (`Balanced` / `Unbalanced`) selects the scheduler at construction; both share frame codec and queues.
- Acceptance: given `Mode=Balanced` on both ends, when both initiate a send/confirm exchange, then no deadlock occurs and each side toggles its own FCB; given `Mode=Unbalanced`, then the secondary never initiates.
- Depends on: F4.2, F4.3. Non-happy: contention arbitration, 2-byte link address broadcast (65535).

**F4.5 Multi-drop bus scheduling** [P1]
- Acceptance: given one bus with 4 secondaries, when one station fails repeatedly, then the other three keep their polling cadence and the failed one backs off.
- Depends on: F4.2. Non-happy: duplicate addresses, broadcast address 255/65535.

**F4.6 Frame gap and half-duplex direction control** [P1]
- Acceptance: given 9600 bps, when two frames are closer than 33 bit times, then the gap is padded before transmission; given RS-485, then DE is raised before sending and released afterwards — verified against a simulated direction controller that records every DE transition, with no hardware involved.
- Depends on: F4.1. Non-happy: configurable turnaround delay, transmit interrupted by read.

### F5 Link abstraction and transports

**F5.1 `link.Conn` uniform interface** [MVP]
- Acceptance: given both the apci and ft12 implementations, when the station layer compiles and runs, then no type assertion appears; `Close` is idempotent and leaves no goroutine behind (goleak).
- Depends on: none. Non-happy: `Send` after `Close` → `ErrClosed`; repeated `Start`.

**F5.2 Built-in transports (TCP, TLS, serial, 101-over-TCP, serial simulator)** [MVP/P1]
- Input → behaviour → output: one FT1.2 codec over `io.ReadWriter`; built-in raw-TCP serial-gateway transport and optional RFC 2217 negotiation; a pseudo-terminal based serial simulator so no physical port is needed for tests, examples or CI.
- Acceptance: given `serial.Sim()` returning a PTY pair, when two `ft12` endpoints are wired to it, then link reset, polling, frame-gap timing and data exchange behave identically to a real port; given a raw-TCP gateway configured with `ft12.DialTCP`, then the same scenario passes; given `net.Pipe`, then the same scenario passes.
- Depends on: F5.1. Non-happy: PTY unavailable on the platform (fall back to `net.Pipe` with the timing assertions skipped), read timeout vs protocol timeout kept distinct, half-close, gateway reconnect.

### F6 Station layer (`station`)

**F6.1 Point store** [MVP]
- Acceptance: given 10k points under concurrent reads and writes, when interrogation runs, then output is ordered by IOA and `-race` reports nothing.
- Depends on: F1.*. Non-happy: duplicate IOA, illegal group number, write during interrogation snapshot.

**F6.2 Interrogation (station / group) auto-answer** [MVP]
- Acceptance: given 200 measurements, when C_IC_NA_1 with QOI=20 arrives, then ACTCON → N frames of SQ=1 data (COT=20) → ACTTERM, addresses consecutive.
- Depends on: F6.1, F6.6. Non-happy: empty point table (ACTCON/ACTTERM still required), out-of-range group, interrogation during interrogation.

**F6.3 Change detection and SOE upload** [MVP]
- Acceptance: given a point changes, when the event leaves the queue, then COT=3, the COS bit is set, and it precedes queued measurements.
- Depends on: F6.1, F6.6. Non-happy: merge vs no-merge within one frame, burst of changes (backpressure).

**F6.4 Telecontrol five-step state machine** [MVP]
- Acceptance: given the outstation is idle, when select then execute arrive with matching objects, then ACTCON/ACTTERM are returned and the point changes; given a mismatched execute, then negative confirmation and the point is untouched.
- Depends on: F6.1. Non-happy: select timeout, duplicate execute, direct-execute mode, non-controllable point, failed check-back.

**F6.5 Clock synchronisation** [MVP]
- Acceptance: given C_CS_NA_1 with policy=accept, then ACTCON is returned and the clock is adjusted; with policy=record, only the deviation is reported.
- Depends on: F1.5. Non-happy: deviation above threshold, clock not writable.

**F6.6 Priority queue** [MVP]
- Acceptance: given changes and 50 measurement frames queued together, when sending, then changes go first; equal priority stays FIFO.
- Depends on: none. Non-happy: queue full, starvation protection.

**F6.7 Initialisation sequence** [MVP]
- Acceptance: given a 104 connection, when `Start` runs, then STARTDT → interrogation → clock sync happen in order and any failure names the failing step.
- Depends on: F3.4, F6.2, F6.5. Non-happy: interrogation timeout, clock sync unsupported (configurable skip).

**F6.8 Reconnect supervisor** [P1]
- Acceptance: given the link is down, when the supervisor is enabled, then reconnect uses exponential backoff and re-runs the initialisation sequence on success.
- Depends on: F6.7. Non-happy: reconnect storm throttling, no reconnect after explicit `Close`.

### F7 Configuration system

**F7.1 Built-in profiles with per-field override** [MVP]
- Acceptance: given `profile.DL5101`, when `T1` is overridden to 5 s, then every other value keeps the guideline default and a printable diff is available.
- Depends on: F2. Non-happy: out-of-range override (T2 ≥ T1, K/W bounds) → error at construction.

**F7.2 Configuration sources and validation** [MVP]
- Acceptance: given defaults + JSON file + CLI override, when they conflict, then the conflicting field and all three values are reported; given a missing required value, then startup fails naming it.
- Depends on: F7.1. Non-happy: unknown field (strict reject or warn, configurable), ms-vs-s unit ambiguity.

**F7.3 Extension points** [MVP]
- Acceptance: given the documented extension points (type registration, transport, behaviour policy, logging/metrics hooks), when the sample implementation is followed, then no core file changes are needed.
- Depends on: F1.7, F5.2. Non-happy: precedence rules when an extension conflicts with built-in behaviour. CSG-specific extension types (planned-value curve, clock deviation) are extension points only for now.

### F8 Observability

**F8.1 Structured logging** [MVP]
- Acceptance: given one link, when logging, then every line carries `proto/role/addr`; `WithLogger(nil)` silences everything.
- Depends on: none. Non-happy: rate limiting for high-frequency events.

**F8.2 Frame-level trace (non-blocking)** [P1]
- Input → behaviour → output: human-readable hex dump of every frame, fed through the same non-blocking capture channel as F11 so a slow terminal can never stall the link.
- Acceptance: given a `TraceWriter` whose writes block for 5 s, when traffic continues, then the link keeps its throughput and the trace reports dropped lines; with a nil writer the path costs one atomic read.
- Depends on: F8.1, F11.1. Non-happy: large frame truncation, interleaved concurrent writes.

**F8.3 Statistics** [P1]
- Acceptance: given 1000 frames, when `Stats()` is read, then sent/received/retransmit/timeout/resync/queue-depth values are exact.
- Depends on: F5.1. Non-happy: counter overflow, read after `Close`.

### F9 Examples (part of the deliverable) [MVP]

The product is a library. Examples are shipped artefacts, not documentation
afterthoughts: every example builds in CI and is exercised by a smoke test.

**F9.1 104 master ↔ outstation example**
- Input → behaviour → output: `examples/104-pair` runs an outstation in-process (or on a port) with a small point table, connects a master, interrogates, changes a point, performs a select/execute, prints both sides' traffic.
- Acceptance: given `go run ./examples/104-pair`, then the full sequence completes and exits non-zero on any failed step; given `-record DIR`, capture files are produced (F11).
- Depends on: F3.*, F6.*. Non-happy: port already in use, empty point table, negative command result printed and explained.

**F9.2 101 master ↔ outstation example over a simulated serial line**
- Input → behaviour → output: `examples/101-pair` wires two `ft12` endpoints through a pseudo-terminal pair (no hardware), covering link reset, polling, class-1/class-2 data and one telecontrol.
- Acceptance: given `go run ./examples/101-pair -mode unbalanced`, then link reset, interrogation and telecontrol succeed over the PTY; given `-mode balanced`, the same scenario succeeds.
- Depends on: F4.*, F5.2, F6.*. Non-happy: PTY unavailable on the platform (documented fallback to `net.Pipe`), peer stops responding (example reports the timeout).

**F9.3 Redundancy and capture examples**
- Acceptance: given `examples/redundancy`, when plane A is closed mid-session, then the master switches to plane B, re-interrogates and prints the switch event; given `examples/capture`, then a record file is written and replayed with identical decode results.
- Depends on: F10.*, F11.*. Non-happy: both planes down (example exits with a clear message).

**F9.4 Debugging CLI (optional)** [P2]
- Acceptance: given `iec104ctl -h HOST -ca 1 -i`, then the link is established and frames are printed; this tool is convenience only and never required for the library's acceptance.
- Depends on: F6.*, F7.*. Non-happy: same as the examples.

### F10 Dual-network redundancy [P1]

**F10.1 Redundancy group and active/standby state machine**
- Input → behaviour → output: two independent links (A/B planes) presented as one `link.Conn`; exactly one link is active and may run the initialisation sequence.
- Acceptance: given both planes up, when the group starts, then only the active plane reaches Transfer and the standby stays in STOPDT while remaining reachable.
- Depends on: F5.1, F6.7. Non-happy: both planes failing, standby promoted while active still alive (split-brain guard).

**F10.2 Failover criteria and flap suppression**
- Acceptance: given t1 timeout / TCP reset / STARTDT failure / data staleness above `Tstale`, when the threshold is crossed `N` consecutive times, then failover happens once; given a second failure inside `Tdwell`, then no switch-back.
- Depends on: F10.1. Non-happy: oscillation between planes, failover during interrogation.

**F10.3 Standby liveness probing**
- Acceptance: given a standby link in STOPDT, when the probe interval elapses, then TESTFR ACT/CON are exchanged (legal while stopped) and the standby is marked healthy without sending user data.
- Depends on: F3.4. Non-happy: probe timeout treated as a failover candidate, probe throttling.

**F10.4 Post-failover re-initialisation and data staleness marking**
- Acceptance: given failover completed, when the new link starts, then STARTDT → interrogation → clock sync run before any point value is published; values cached from the old plane are marked stale until interrogation finishes.
- Depends on: F6.2, F6.7. Non-happy: interrogation fails on the new plane (retry or fail back), partial interrogation.

### F11 Frame recording (capture) [P1]

Recording is a **side tap**, never part of the data path: the protocol goroutine only
copies the wire bytes into a pooled slot and advances a lock-free ring; formatting and
disk IO happen on a separate goroutine. Recording is disabled by default.

**F11.1 Non-blocking capture tap**
- Input → behaviour → output: at every link-layer Tx/Rx boundary, record wire bytes plus metadata (direction, timestamp, plane/link, APCI type, sequence numbers, decode status) — raw bytes, so frames that fail to decode are still recorded.
- Acceptance: given a writer blocked for 5 s, when 1e6 frames flow, then protocol goroutines never block, throughput drop stays under 5%, and `Dropped` exactly equals the overflow count; given a nil recorder, the path costs one atomic read.
- Depends on: F5.1. Non-happy: recorder panic (recovered, link unaffected), oversize frame truncated with a flag, per-direction/type filter evaluated before the copy.

**F11.2 Bounded ring buffer and drop policy**
- Input → behaviour → output: fixed-capacity ring of preallocated slots; producer never allocates; policy is overwrite-oldest (default) or drop-newest, both counted.
- Acceptance: given capacity N and a burst of 10N, then memory stays flat, `Dropped` is exact, and the configured policy is observable in the retained frames.
- Depends on: F11.1. Non-happy: slot still owned by the writer while the producer wraps (generation counter prevents reuse), wrap-around race under `-race`.

**F11.3 Record file format and rotation**
- Input → behaviour → output: self-describing binary file (magic, version, profile, link identity) with size- and time-based rotation; files are `0600`; optional `fsync` interval.
- Acceptance: given a 100 MB limit, when reached, then a new file starts with a timestamp suffix, no record is split across files, and the header alone is enough to identify protocol and profile.
- Depends on: F11.1. Non-happy: disk full → degrade to dropping plus a warning event, never fail the link; truncated tail detected on read; version mismatch reported.

**F11.4 Replay**
- Input → behaviour → output: feed a recorded file back through the decoder or into a simulated link, preserving timestamps (optionally compressed in time).
- Acceptance: given a record file, when replayed, then every frame decodes to the same result as live traffic, including frames that previously produced decode errors.
- Depends on: F11.3, F1.1. Non-happy: truncated last record, header/link mismatch when replaying into a different profile.

### F12 Performance baseline [P1]

Performance is a deliverable, not a side note: benchmarks are committed, run in CI,
and compared against a stored baseline.

**F12.1 Codec micro-benchmarks**
- Input → behaviour → output: per-type `Encode`/`Decode`, APCI and FT1.2 frame codecs, checksum, CP56Time2a — reported as ns/op and allocs/op.
- Acceptance: `go test -bench` covers every hot path; `-benchmem` shows 0 allocs for ASDU encoding, for `DecodeInto` with a reused buffer, and for frame codecs; the convenience `Decode` path allocates at most one header per information object (interface boxing); results are recorded in `bench/BASELINE.md`.
- Depends on: F1.*, F3.1, F4.1. Non-happy: benchmarks that regress silently (must be in the CI comparison list).

**F12.2 End-to-end throughput, latency and memory**
- Input → behaviour → output: in-process master ↔ outstation over a pipe; frames/s at 1, 10 and 100 concurrent links; interrogation latency for a 4096-point outstation (p50/p95/p99); resident memory per idle link.
- Acceptance: measured budgets published and enforced as targets — single link ≥ 20k ASDU/s, 100 links aggregate ≥ 500k ASDU/s with no goroutine growth beyond 4 per link, 4096-point interrogation p99 ≤ 300 ms over loopback, ≤ 64 KB per idle link.
- Depends on: F5.1, F6.2. Non-happy: throughput collapse under capture enabled (must stay within the F11.1 5% budget), GC pauses distorting latency (report with and without `GOGC` tuning).

**F12.3 Regression gate**
- Input → behaviour → output: `benchstat` comparison of the current run against the committed baseline; a regression above the threshold fails the job (advisory for the first two releases).
- Acceptance: given a 25% slowdown in one benchmark, when CI runs, then the job reports the affected benchmark by name and the delta.
- Depends on: F12.1, F12.2. Non-happy: noisy machines producing false positives (require N repetitions, use median).

## 3. UI handoff → design-router

No graphical interface; the deliverable is a library. This section covers the example
programs' console output, since those are what a new user sees first. `design-router`
is only engaged if a TUI is commissioned later.

| Screen/flow | Feature IDs | States to cover | M3 semantic roles (candidate) |
| ----------- | ----------- | --------------- | ----------------------------- |
| `examples/104-pair` session output | F9.1, F6.7 | connecting / connected / link down / timeout / empty point table / negative response | N/A (terminal); if a TUI is built: surface / on-surface / error |
| `examples/101-pair` simulated serial output | F9.2, F4.2, F4.5 | PTY unavailable / link resetting / polling timeout / multi-drop degradation | same as above |
| `examples/redundancy` failover output | F9.3, F10.2 | active plane / switch reason / recovering / both planes down | same as above |
| `examples/capture` record and replay output | F9.3, F11.3, F11.4 | recording / rotation / disk-full warning / dropped frames / replay progress | same as above |
| Error and configuration validation output | F7.2, F8.1 | three-layer conflict / unknown field / out-of-range value | same as above |

## 4. Code handoff → plan-weave / gh stack

### 4.1 Topology

```text
repo: gythialy/go60870
module: github.com/gythialy/go60870
go: 1.26
license: MIT
deliverable: library (importable packages) + runnable examples; CLI is optional tooling
deps: core has no third-party dependency; transport/serial uses go.bug.st/serial;
      tests and the serial simulator may use creack/pty (PTY only, no hardware)
status: experimental / WIP
```

| Module/entity | Feature IDs | Interface boundary | Acceptance source | Priority |
| ------------- | ----------- | ------------------ | ----------------- | -------- |
| `iec` | F1.1–F1.7, F2 | `Decode`/`Encode`, sealed `Object`, `Register` | T1, T2, T3 | MVP |
| `link` | F5.1, F5.2 | `link.Conn`, `Event`, `SendOptions` | T4, T8 | MVP |
| `apci` | F3.1–F3.6 | `apci.Dial`/`Listen`, `Options` | T1, T2, T4, T9 | MVP / P1 |
| `ft12` | F4.1–F4.6 | `ft12.Open`, `ft12.DialTCP`, `Bus.Addr`, `Options.Mode` | T1, T2, T5, T9 | P1 |
| `station` | F6.1–F6.8 | `Master`, `Outstation`, `Store`, `Command` | T4, T6 | MVP / P1 |
| `station/redundancy` | F10.1–F10.4 | `redundancy.New(a, b link.Conn, Policy)` implementing `link.Conn` | T11 | P1 |
| `capture` | F11.1–F11.4, F8.2 | `Recorder`, `Record`, `CaptureOptions` | T12 | P1 |
| `profile` | F7.1–F7.2 | value type `Profile` + `With` | T8 | MVP |
| `transport/*` | F5.2, F4.6 | `io.ReadWriter`, `DirectionController`, `serial.Sim()` | T5 | P1 |
| `examples/*` | F9.1–F9.3 | runnable `main` packages, `-h`/`-record` flags | T7 | MVP |
| `cmd/*` | F9.4 | CLI flags and output format | T7 | P2 |
| `bench/` | F12.1–F12.3 | committed results, `make bench` target | T13 | P1 |

### 4.2 Test plan

| ID | Layer | Content | Covers F-IDs | Gate |
| -- | ----- | ------- | ------------ | ---- |
| T1 | Vector tests | Byte-exact assertions against standard figure vectors (101 tables 2/4, 104 figures 6–8, guideline sample frames) | F1.1–F1.5, F3.1, F4.1 | 100% pass; a missing vector means "not covered" |
| T2 | Property / fuzz | `FuzzASDU`, `FuzzFT12`, `FuzzAPCI`: round-trip equality, no panic, no out-of-bounds | F1.6, F3.1, F4.1 | 30 s per target, every CI run |
| T3 | Codec negatives | Short frame, unknown COT, N vs payload mismatch, non-consecutive SQ, illegal time tag | F1.*, F2 | At least one case per error code |
| T4 | State machine | Controllable clock + `net.Pipe`: t1/t2/t3, k/w saturation, sequence wraparound, STARTDT/STOPDT, TESTFR, unknown-type mirroring | F3.2–F3.5, F5.1 | Branch coverage ≥ 90% for apci/ft12/station |
| T5 | Simulated serial | PTY pair (`serial.Sim()`) for every 101 scenario; frame-gap timing; RS-485 DE transitions against a recording controller. No physical port is ever required | F4.1, F4.5, F4.6, F5.2 | Runs everywhere; falls back to `net.Pipe` when PTY is unavailable |
| T6 | End-to-end simulation | In-process master ↔ outstation scripts: connect → interrogate → change → telecontrol (select/execute/negative) → clock sync → STOPDT/STARTDT | F6.1–F6.7 | One case per scenario, all green |
| T7 | Example smoke | Every `examples/*` builds and runs its standard sequence (104 pair, 101 pair over PTY, redundancy, capture) in CI | F9.1–F9.3 | Failure blocks the build |
| T8 | Configuration matrix | Pairwise sampling of profile × field lengths × strict/lenient × address length | F2, F3.5, F7.1, F7.2 | Conflicting combinations must error, not silently proceed |
| T9 | Race / leak / soak | `-race` everywhere; `goleak`; 30-minute soak plus k-window stress | F5.1, F3.2, F6.6 | Zero races, zero leaks |
| T10 | Interop (non-blocking) | Master and outstation against lib60870 (Docker) | F3.* | Non-blocking job |
| T11 | Redundancy failover | Fault injection on plane A/B: TCP reset, black-hole (t1), stale data, flap storm | F10.1–F10.4 | Deterministic clock; exactly one switch per injected fault |
| T12 | Capture without blocking | Writer blocked / slow disk / disk full / 1e6-frame burst; benchmark enabled vs disabled; rotation and replay equality | F11.1–F11.4, F8.2 | Enabled path ≤ 200 ns/frame and 0 allocs; protocol path never blocks; dropped counts exact |
| T13 | Performance | `go test -bench` for every codec, APCI and FT1.2 frame paths, end-to-end at 1/10/100 links, 4096-point interrogation latency, memory per idle link; `benchstat` against the committed baseline | F12.1–F12.3 | Budgets in F12 met; a >20% regression is reported with the benchmark name |

CI gates: `go vet`, `golangci-lint`, `go test -race ./...`, core package coverage ≥ 80%,
short fuzz run, `goleak`, examples smoke (T7), nightly `make bench` with `benchstat`
comparison against `bench/BASELINE.md`.

Test infrastructure (implementation mechanics, not features): `internal/sim`
(in-process master/outstation, controllable clock, scripted scenarios),
`internal/testvec` (vector loading and assertion), `testdata/vectors/*.json`.

## 5. Traceability

| F-ID | Screen | Component | Test | PR/task |
| ---- | ------ | --------- | ---- | ------- |
| F1.1 | N/A | `iec/asdu.go` | T1, T2, T3 | TBD |
| F1.2 | N/A | `iec/object.go` | T1, T2 | TBD |
| F1.3 | N/A | `iec/object.go` | T1, T3 | TBD |
| F1.4 | N/A | `iec/object.go` | T1, T3 | TBD |
| F1.5 | N/A | `iec/time.go` | T1, T2 | TBD |
| F1.6 | N/A | `iec/asdu.go` | T1, T2 | TBD |
| F1.7 | N/A | `iec/registry.go` | T2, T3 | TBD |
| F2 | N/A | `iec/fieldlen.go` | T3, T8 | TBD |
| F3.1 | CLI | `apci/frame.go` | T1, T2 | TBD |
| F3.2 | N/A | `apci/conn.go` | T4 | TBD |
| F3.3 | N/A | `apci/timers.go` | T4 | TBD |
| F3.4 | N/A | `apci/conn.go` | T4 | TBD |
| F3.5 | N/A | `apci/conn.go` | T4, T8 | TBD |
| F3.6 | N/A | `apci/dial.go` | T4 | TBD |
| F4.1 | CLI | `ft12/frame.go` | T1, T2 | TBD |
| F4.2 | CLI | `ft12/primary.go` | T4, T5 | TBD |
| F4.3 | N/A | `ft12/secondary.go` | T4, T5 | TBD |
| F4.4 | N/A | `ft12/balanced.go` | T4, T5 | TBD |
| F4.5 | CLI | `ft12/bus.go` | T5 | TBD |
| F4.6 | N/A | `transport/serial` | T5 | TBD |
| F5.1 | N/A | `link/conn.go` | T4, T9 | TBD |
| F5.2 | N/A | `transport/pipe`, `ft12/dial.go` | T5 | TBD |
| F6.1 | N/A | `station/store.go` | T6, T9 | TBD |
| F6.2 | CLI | `station/interrogate.go` | T6 | TBD |
| F6.3 | CLI | `station/outstation.go` | T6 | TBD |
| F6.4 | CLI | `station/command.go` | T6 | TBD |
| F6.5 | N/A | `station/clock.go` | T6 | TBD |
| F6.6 | N/A | `station/outstation.go` | T6 | TBD |
| F6.7 | CLI | `station/master.go` | T6, T7 | TBD |
| F6.8 | N/A | `station/master.go` | T6 | TBD |
| F7.1 | CLI | `profile/*.go` | T8 | TBD |
| F7.2 | CLI | `profile/validate.go` | T8, T7 | TBD |
| F7.3 | N/A | all packages | T3, T8 | TBD |
| F8.1 | N/A | all packages | T7 | TBD |
| F8.2 | CLI | `link/trace.go` | T7 | TBD |
| F8.3 | CLI | `link/stats.go` | T4 | TBD |
| F9.1 | Example | `examples/104-pair` | T7, T6 | TBD |
| F9.2 | Example | `examples/101-pair` | T7, T5 | TBD |
| F9.3 | Example | `examples/redundancy`, `examples/capture` | T7, T11, T12 | TBD |
| F9.4 | CLI (opt.) | `cmd/iec104ctl`, `cmd/iec101ctl` | T7 | TBD |
| F12.1 | N/A | `bench/codec_test.go` | T13 | TBD |
| F12.2 | N/A | `bench/e2e_test.go` | T13 | TBD |
| F12.3 | N/A | `bench/BASELINE.md`, CI job | T13 | TBD |
| F10.1 | CLI | `station/redundancy` | T11 | TBD |
| F10.2 | CLI | `station/redundancy` | T11 | TBD |
| F10.3 | N/A | `apci/conn.go` | T11, T4 | TBD |
| F10.4 | N/A | `station/redundancy` | T11, T6 | TBD |
| F11.1 | N/A | `capture/tap.go` | T12 | TBD |
| F11.2 | N/A | `capture/ring.go` | T12, T9 | TBD |
| F11.3 | CLI | `capture/file.go` | T12 | TBD |
| F11.4 | CLI | `capture/replay.go` | T12, T1 | TBD |
| F8.2 (rev.) | CLI | `link/trace.go` | T12 | TBD |

## Open questions

- CSG extension types (planned-value curve, clock-deviation collection): TypeID and
  encoding are not specified yet. Only an extension point (F1.7) is provided; sample
  frames are needed before implementation.
- Redundancy policy defaults (N consecutive failures, `Tstale`, `Tdwell`) must be
  confirmed against field practice; the type and state machine are fixed, the numbers
  are configuration.
- Coverage threshold is set to 80% for core packages; adjust if the team prefers 85%.
- Go 1.26 is the minimum; bump only when a required standard-library feature appears.
- Performance budgets in F12.2 are first estimates (20k ASDU/s per link, 4096-point
  interrogation p99 ≤ 300 ms, ≤ 64 KB per idle link). They will be re-baselined after
  P2 with real measurements on the target host; the test gate stays, the numbers move.
- Serial verification is simulated only (PTY). No physical port or RS-485 converter is
  part of the acceptance path; a manual hardware smoke test is out of scope unless a
  device is provided.
