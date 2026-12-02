# g60870 architecture

> **Status:** experimental / work in progress. This document describes the architecture
> as built: behaviour that has been measured is stated as measured, and the numbers
> behind it are in [`performance-baseline.md`](./performance-baseline.md). Deviations
> found during implementation must be written back here, not discovered by a reader.

Companion document: [`docs/product/feature-breakdown.md`](../product/feature-breakdown.md)
says *what* ships and how it is accepted. This document says *how it is built* and why.

---

## 1. Goals and constraints

| Goal | Consequence |
| --- | --- |
| One library, two protocols (IEC 60870-5-101 and -104) | The application layer is shared; all protocol differences live in the link layer |
| Importable, no runtime dependencies | Core packages use only the standard library; the serial transport is a separate subpackage and standard library only as well |
| Behaviour is testable without hardware | Clock is injectable; serial is a PTY pair; the peer is simulated in-process |
| Configuration, not constants | Every timeout, window and field length comes from a profile value |
| Recording never disturbs traffic | Capture is a bounded, lock-free side tap |
| Failure is explicit | Sentinel errors and typed protocol errors; no silent truncation or swallowing |
| Experimental until proven | `v0.x`, API churn allowed, acceptance defined by vectors and budgets |

Non-goals: IEC 60870-5-102/-103, IEC 61850, IEC 62351, GUI tooling, business data
modelling (engineering units, alarm processing).

---

## 2. Layering

```
┌───────────────────────────────────────────────────────────────────┐
│ station        master / outstation semantics                       │
│                point store · interrogation · telecontrol · clock   │
│                depends on: iec, link                               │
├───────────────────────────────────────────────────────────────────┤
│ redundancy     one link.Conn over two planes                       │
│                depends on: link  (NOT station)                     │
├───────────────────────────────────────────────────────────────────┤
│ apci (104)                 │ ft12 (101)                            │
│ frames · seq · k/w · t1-3  │ FT1.2 · FCB · class 1/2 · polling      │
│ depends on: link           │ depends on: link                      │
├───────────────────────────────────────────────────────────────────┤
│ link           Conn · Event · SendOptions · State · Stats          │
│                capture tap contract · errors                       │
│ depends on: nothing                                                │
├───────────────────────────────────────────────────────────────────┤
│ iec            TypeID · COT · ASDU · Objects · information elements │
│ depends on: nothing                                                │
└───────────────────────────────────────────────────────────────────┘
        transport: net.Conn · net.Pipe · pseudo-terminal pair · TLS
        (serial is simulated, §8.7; no serial port driver is implemented yet)
```

**Dependency rule (enforced in review):**

1. `iec` and `link` import only the standard library and each other's *absence* —
   `iec` never imports `link`, and `link` never imports `iec`.
2. `apci` and `ft12` move **opaque PDU bytes**. They do not decode ASDUs.
3. `station` is the only layer that both decodes ASDUs and drives a link.
4. `redundancy` is generic over `link.Conn`; it re-runs station initialisation through
   a callback rather than importing `station`.

Rule 2 is what makes 101 and 104 share a station layer: if the link layer understood
ASDUs, a second protocol would need a second copy of that understanding.

---

## 3. Design decisions

| # | Decision | Alternatives rejected | Why |
| --- | --- | --- | --- |
| D1 | Link layer transports opaque bytes | Links decode ASDU and deliver objects | Keeps station layer protocol-agnostic; 101 and 104 share it |
| D2 | `iec.Object` is a sealed interface with per-type structs | One generic `InformationElement[][]` container | Compile-time safety, exhaustive switch, no caller casts |
| D3 | SQ=1 decodes to N consecutive objects, the flag is preserved | A dedicated sequence container type | Callers see plain objects; re-encoding stays byte-exact |
| D4 | Single-owner goroutine per link, commands over channels | Shared state behind a mutex | No interleaving bugs, deterministic order, no lock ordering issues |
| D5 | Timers behind a `Clock` interface | `time.AfterFunc` called directly | Tests advance time instead of sleeping |
| D6 | Session writes are serialised by one writer goroutine | Caller writes under a lock | Partial writes and flush ordering stay in one place |
| D7 | Capture is a bounded ring plus a drop counter | Unbounded queue; blocking writer; `io.Writer` in the hot path | Memory is bounded and the protocol path can never block |
| D8 | Redundancy implements `link.Conn` | Station knows about planes | Station code is identical with and without redundancy |
| D9 | Profiles are values with `With` overrides | Mutable global defaults; per-call setter soup | Copyable, diffable, race-free; conflicts surface at construction |
| D10 | Errors are sentinels plus `ProtocolError{layer, fault, detail}` | `fmt.Errorf` strings | Callers can classify `ErrTimeout` vs `ErrStopped` vs a protocol violation |
| D11 | 101 multiplies one `Bus` into per-address links | One link per physical port | A serial line carries many outstations; station code sees one link per address |
| D12 | `redundancy` re-initialises via a callback | Redundancy imports station and calls Interrogate itself | Keeps the dependency graph acyclic |
| D13 | Record files are a self-describing binary format | pcapng only; plain text | No dependency, compact, and a dump without its profile is undecodable anyway |
| D14 | Examples are type-checked by `go vet ./...` in CI, compiled by `make examples`, and the two that ship a test are smoke-tested by `go test ./...`; the sessions they demonstrate are what `e2e` runs end to end | Examples as documentation snippets | "Runs on the author's machine" is not acceptance |

---

## 4. Package layout and boundaries

The tree, one line per file that carries a boundary. Test files are beside the
code they test; files whose purpose the name already gives are left out.

```
iec/            application layer: ASDU, objects, information elements
  typeid.go     TypeID, categories, names, reserved ranges
  cot.go        Cause of transmission (reason + PN + Test)
  fieldlen.go   FieldLengths validation
  decoder.go    zero-copy cursor with sticky error
  encoder.go    preallocating cursor
  asdu.go       header + objects encode/decode, SQ handling, the four entry points
  object.go     sealed Object interface and per-type structs, value codecs
  quality.go    quality bit fields
  time.go       CP16Time2a, CP24Time2a, CP56Time2a
  arena.go      per-type object storage for zero-allocation decoding (§5.5)
  registry.go   TypeID -> codec, Register, RawObject
  errors.go

link/           the transport-agnostic contract, and nothing else
  conn.go       Conn, Event, SendOptions, State, Stats, the sentinel errors

apci/           IEC 60870-5-104 link layer
  frame.go      APCI I/S/U encode/decode, resync reader
  conn.go       session state machine, k/w, policies
  timers.go     t1/t2/t3 on top of Clock
  dial.go       Dial / Listen, TLS
  profile.go    the k/w windows and t1-t3 a profile carries

ft12/           IEC 60870-5-101 link layer
  frame.go      single char / fixed / variable frames, checksum
  bus.go        physical channel, frame gap, address multiplexing
  primary.go    reset, polling, FCB, retries, multi-drop
  secondary.go  responses, class 1/2 queues, ACD/DFC
  balanced.go   balanced scheduler
  profile.go    the link procedure, retry budget and t1 a profile carries
  capture.go    the octets of a frame that failed to decode, for the recorder

station/        master and outstation semantics on top of a link
  store.go      concurrent point table, groups, change feed
  master.go     initialisation sequence, command helpers
  outstation.go device model, event emission
  interrogate.go station/group interrogation answering
  command.go    select/execute/terminate state machine
  clock.go      clock synchronisation policies
  queue.go      weighted priority queue
  supervisor.go the optional reconnect supervisor

redundancy/     plane group implementing link.Conn (group, plane, gate, phase,
                policy, clock, errors) — a package of its own, never a child of
                station (§10)

profile/        IEC104, DL5104, IEC101, DL5101, With, Validate
capture/        ring, recorder, self-describing record files, replay, trace
transport/      serial: pseudo-terminal and net.Pipe simulation (no serial port
                driver and no TCP serial gateway yet)
internal/       buildinfo — version stamping, not part of the API
cmd/            debugging CLIs: iec104 (master), replay (record dump)
e2e/            whole-stack sessions: 104 over a socket, 101 over a PTY
examples/       104-pair, 101-pair, redundancy, capture — compiled by
                `make examples`, smoke-tested where a test comes with them (D14)
scripts/        coverage-gate.sh, bench-gate.sh and the committed bench baseline
```

---

## 5. Application layer (`iec`)

### 5.1 Data model

```go
type ASDU struct {
    Type    TypeID
    Cause   Cause      // reason (6 bits) + PN + Test
    OA      uint8      // meaningful only when COTLen == 2
    CA      uint16
    SQ      bool       // sequence flag, preserved across a round trip
    Objects []Object
}

type Object interface {
    Addr() uint32
    object() // sealed: only this package can implement it
}
```

Concrete objects carry only what the standard puts on the wire. A timestamp is a
pointer field on the object (`T *CP56Time2a`) rather than a separate object type per
time format, so `M_SP_NA_1`, `M_SP_TA_1` and `M_SP_TB_1` share one shape while still
encoding differently according to `TypeID`.

### 5.2 Codec

Two cursors, both allocation-free:

```go
type Decoder struct { b []byte; i int; err error }
func (d *Decoder) U8() uint8       // 0 on error, error is sticky
func (d *Decoder) U16() uint16
func (d *Decoder) Bytes(n int) []byte
func (d *Decoder) Err() error      // single check at the end
```

Sticky errors replace per-field `if err != nil` noise; one check at the end is both
faster and harder to forget. The encoder writes into a caller-provided buffer and
returns the length used, so encoding a frame performs no allocation.

### 5.3 Sequence handling

`Decode` expands SQ=1 into N objects with consecutive addresses but keeps `SQ == true`.
`Encode` validates continuity and writes the sequence form. A caller that reshuffles
addresses must clear `SQ`, otherwise the encoder returns `ErrSequenceAddr` — silently
reordering a sequence would corrupt IOA addressing on the wire.

### 5.4 Extension types

```go
iec.Register(TypeID(224), iec.Codec{
    Decode: func(d *iec.Decoder, addr uint32, fl iec.FieldLengths) (iec.Object, error),
    Encode: func(e *iec.Encoder, o iec.Object, fl iec.FieldLengths) error,
})
```

Standard ranges (1–127) cannot be overridden; the registry returns an error. This is
deliberate: a library that lets a caller redefine `M_SP_NA_1` produces undiagnosable
interoperability failures.

### 5.5 Measured: zero-allocation decoding

An interface-typed `Object` boxes on the heap, so a decoded ASDU that hands objects out
as `[]Object` pays one allocation per object unless the objects come from typed storage.
The package has four entry points, and they differ exactly in who owns that storage:

```go
func (a *ASDU) AppendTo(dst []byte, fl FieldLengths) ([]byte, error)
func DecodeArena(dst *ASDU, buf []Object, ar *Arena, b []byte, fl FieldLengths) (*ASDU, error)
func DecodeInto(dst *ASDU, buf []Object, b []byte, fl FieldLengths) (*ASDU, error)
func Decode(b []byte, fl FieldLengths) (*ASDU, error)
```

These are measured, not intended. `AppendTo` and `DecodeArena` allocate nothing on the
committed benchmark set; `DecodeInto` allocates one boxed object per information object
**by design** — it is the convenience path for a caller that does not want to keep an
arena, and D2 (the sealed `Object` interface) is what makes the box unavoidable there;
`Decode` adds the object slice on top. The values, the method that produced them, and
the shapes still outside the zero (a time tag, a `File`/`Raw` payload copy, a registered
extension type) live in [`performance-baseline.md`](./performance-baseline.md) §2–§3 and
its dated updates. This section records the decision, not the table.

**Arena lifetime rule.** A decoded ASDU points into the arena and into `buf`, so both
must outlive it: the `Arena` must not be reserved for the same type again, and nothing
may decode into it again, while the result is in use. Reserving a *different* type is
safe and is what lets one arena hold several decoded ASDUs at once — only that type's
slice grows.

**Decision:** encode is zero-allocation; decode is zero-allocation through `DecodeArena`
with a reused buffer and a reserved arena; the convenience path costs one boxed object
per information object, and that cost is accepted rather than engineered away. The
alternative — a global object pool — would distort the API to satisfy a benchmark, so it
is rejected.

---

## 6. Link abstraction (`link`)

```go
type Conn interface {
    Start(ctx context.Context) error
    Send(ctx context.Context, pdu []byte, opts SendOptions) error
    Recv() <-chan Event
    State() State
    Stats() Stats
    Close() error
}

type SendOptions struct {
    Class   Class  // 101 only: class 1 (events, command responses) or class 2
    NoReply bool   // 101 only: send / no reply (broadcast)
    Addr    uint16 // 101 only: link address; 104 ignores it
}

type Event struct {
    Kind EventKind // Data, LinkUp, LinkDown, TransferStarted, TransferStopped
    PDU  []byte
    Err  error
}
```

`Conn` is deliberately small. Everything protocol-specific (windows, FCB, polling)
lives below it; everything semantic (interrogation, telecontrol) lives above it.

**Ownership:** one goroutine owns the link state. `Send`, `Start` and `Close` post
commands to it and wait for a reply; the read goroutine only parses and posts. No
state field is touched by two goroutines, so no lock protects protocol state.

**Back-pressure:** the inbound `Recv()` channel is bounded (default 1024). When the
consumer falls behind, the read loop blocks, which propagates to TCP or to the frame
gap on serial. Dropping inbound data silently is never an option: the peer believes it
was delivered.

---

## 7. IEC 104 link (`apci`)

### 7.1 Frames

```
I: 68H | L | C1 C2 C3 C4 | ASDU...         L = 4 + len(ASDU), 4 <= L <= 253
S: 68H | 04H | 00 00 | V(R)                acknowledgement only
U: 68H | 04H | 07/0B/13/23/43/83 | 00 00   STARTDT/STOPDT/TESTFR act/con
```

Octet 1 bit 1 discriminates the format: `0` = I, `01` = S, `11` = U. Sequence numbers
are 15 bits, modulo 32768, and reset to zero on every new TCP connection.

### 7.2 Session state

```
             TCP established
                    │
              ┌─────▼─────┐  STARTDT act/con   ┌──────────┐
              │  Stopped  │───────────────────▶│ Transfer │
              │ (default) │◀───────────────────│          │
              └─────┬─────┘   STOPDT act/con   └────┬─────┘
                    │                               │
                    └──────── t1 / TCP failure ─────┘
                                   │
                                   ▼
                                 Closed
```

- A fresh connection is **STOPDT**. Only U frames may be exchanged until STARTDT is
  confirmed; `Send` returns `ErrStopped` without touching the socket.
- STARTDT is the controlling station's to send (§5.5). A link built for a controlled
  station is **passive** (`Options.Passive`, or `SetPassive`, which
  `station.NewOutstation` calls): it never sends act, `Start` returns once the
  transport is up, and data transfer begins on the master's act.
- `t1` runs while unacknowledged I frames or a TESTFR exist; expiry closes the link.
- `t2` runs while received I frames are unconfirmed; expiry (or reaching `w`) sends an
  S frame.
- `t3` resets on any frame received or sent; expiry sends TESTFR ACT.
- Reaching `k` unacknowledged sends blocks `Send` until an acknowledgement or context
  cancellation. Frames are never dropped to satisfy the window.

### 7.3 Policies

| Situation | Default | Configurable alternative |
| --- | --- | --- |
| Byte stream not starting with `0x68` | Skip and resync, count `Stats.Resync` | — |
| Length outside 4..253 | Close link, `ProtocolError` | — |
| Sequence gap | Close link | Log and continue (`Strict=false`) |
| Unknown or disallowed TypeID | Reply with COT 44 negative confirmation | Drop silently (`DropUnknown`) |
| I/S frame while STOPDT | Close link | — |
| Contradictory policy pair | Rejected at construction | — |

Policies are a value, validated once at construction, never re-read per frame.

---

## 8. IEC 101 link (`ft12`)

### 8.1 Frame formats

| Format | Layout | Use |
| --- | --- | --- |
| Single character | `E5H` | Positive acknowledgement without user data |
| Fixed | `10H · C · A · CS · 16H` | Link control (reset, status, data request) |
| Variable | `68H · L · L · 68H · C · A · ASDU… · CS · 16H` | User data |

`CS = (C + A + ASDU) mod 256` for variable frames, `(C + A) mod 256` for fixed frames.
The maximum frame length is a function of the baud rate (60/100/200/255 bytes at
300/600/1200/>1200 bps).

### 8.2 Control field

Per Q/CSG110007-2012 表 3 (link control field format), which reproduces
IEC 60870-5-2 §6.1.2, read from bit 8 down to bit 1:

| Bit | Downstream (initiating) | Upstream (responding) |
| --- | --- | --- |
| 8 | RES = 0 | RES = 0 |
| 7 | 1 (primary) | 0 (secondary) |
| 6 | FCB | ACD (class-1 data pending) |
| 5 | FCV | DFC (buffer full) |
| 4..1 | function code | function code |

> The mapping is verified, not assumed: every function code in both directions, with
> the two flag bits set and clear, is frozen as a literal octet in
> [`ft12/control_test.go`](https://github.com/gythialy/g60870/blob/main/ft12/control_test.go) (`TestCtrlGoldenPrimary`,
> `TestCtrlGoldenSecondary`), and each case is round-tripped through both frame
> formats. A transposed control field is the classic 101 interoperability bug; here it
> fails a test rather than a commissioning.

### 8.3 Bus and addressing

One physical channel carries several outstations. The bus owns framing, checksum,
inter-frame gap and half-duplex direction; each address becomes its own `link.Conn`:

```go
pair := serial.Sim()  // any io.ReadWriter; transport/serial is the simulated one
bus := ft12.NewBus(pair.A, ft12.Options{Baud: 9600, Mode: ft12.ModeUnbalanced})
l1, _ := ft12.NewPrimary(bus, 1)   // one link.Conn per station address
```

The link address is one octet by default and two when the line says so:
`Options.AddrLen` (or the profile's `LinkAddrLen` through `OptionsFromProfile`)
sets the width, `Frame.Addr` is a `uint16`, and the variable frame length octet
counts the address octets, so a two-octet address is `L = len(ASDU) + 4`. A frame
is not self-describing in that field — a variable frame's length cannot separate
the address octets from the ASDU — so the width is line configuration on both
ends, and the codec rejects an address that does not fit rather than narrowing it.
`profile.IEC101` ships one octet, which is the standard's default; a regional
configuration that needs two sets `LinkAddrLen` and gets frames the codec can
actually produce.

This is D11: without it, every station-layer code path would need to know about
multi-drop polling.

### 8.4 Unbalanced primary

```
reset (FC=0) ──▶ ack ──▶ ready
   │
   ├─▶ FC=11 poll class 2 ──▶ FC=8 data  |  FC=9 no data
   │        └─ ACD=1 ──▶ FC=10 poll class 1 ──▶ repeat until ACD=0
   ├─▶ command ──▶ FC=3 send/confirm ──▶ FC=0/1
   └─▶ idle past t3 ──▶ FC=9 request link status
```

- FCB toggles after each successful confirmed exchange; a retry keeps FCB unchanged so
  the secondary can detect the duplicate and repeat its previous answer.
- Six failed attempts degrade the link to status polling; repeated failure disables the
  station without stalling the other addresses on the bus.
- The scheduler is round-robin with a fairness cap: one dead station cannot consume the
  polling budget.

### 8.5 Unbalanced secondary

Never initiates. Holds two queues:

| Queue | Contents | Signal |
| --- | --- | --- |
| Class 1 | Events, changes, SOE, command responses, end of initialisation | ACD = 1 when non-empty |
| Class 2 | Interrogation responses, cyclic data, background scan | One frame per FC=11 |

Answers FC=11 with class-1 data when both queues have data (class 1 wins), sets DFC when
the buffer is full, and repeats the last response when FCB has not changed.

### 8.6 Balanced mode

Selected by `Options.Mode`. Both stations may initiate; each direction keeps its own
FCB. Contention is resolved by the frame-gap rule: a station that has just transmitted
yields the line for one gap before initiating again.

### 8.7 Simulated serial

`transport/serial.Sim()` returns a PTY pair. Two `ft12` endpoints are wired to it, so
frame gap, turnaround and direction control are exercised in CI. When no PTY is
available the test falls back to `net.Pipe` and skips timing assertions. Hardware is
never required.

---

## 9. Station layer (`station`)

### 9.1 Point store

```go
type Point struct {
    IOA   uint32
    Kind  ValueKind
    Value any
    Group int       // interrogation group 1..16
    TS    time.Time
}
```

Snapshots are taken under a read lock into a slice and returned; no IO happens while a
lock is held. Change notifications go through a bounded channel, never a direct
callback into the store from the writer path.

### 9.2 Interrogation

```
master                       outstation
  │  C_IC_NA_1 ACT QOI=20  ──▶
  │  ◀── ACTCON
  │  ◀── data SQ=1 COT=20 (N frames, 127 objects or frame-limit bound)
  │  ◀── ACTTERM
```

An in-progress flag rejects a second interrogation with the standard "unknown" reason
rather than interleaving two answers. Group interrogation (QOI 21..36) uses the same
state machine with a group filter.

### 9.3 Telecontrol

```
Idle ──select──▶ Selected(addr, cmd, deadline)
Selected ──execute(match)──▶ Executed ──ACTTERM──▶ Idle
Selected ──timeout──▶ Idle
any      ──mismatch / not controllable──▶ negative confirmation ──▶ Idle
```

The selected command (value, qualifier and IOA) is stored and compared at execute time.
Direct-execute mode skips the select state when the profile or point allows it.

### 9.4 Initialisation

| Protocol | Sequence |
| --- | --- |
| 104 | TCP → STARTDT → interrogation → clock sync |
| 101 | link reset → reset user process → `M_EI_NA_1` → interrogation → clock sync |

Every step is named. A failure returns `InitError{Step: "interrogation", Err: ...}`
rather than a bare timeout.

### 9.5 Master without a goroutine of its own

`Master` is a thin coordinator over `link.Conn`: `Send` is synchronous, and ordering is
guaranteed by the link's single writer. The only long-running piece is the optional
reconnect supervisor, which is a goroutine with an explicit `Close`.

---

## 10. Redundancy

```
                 ┌─────────────────────────────────────┐
  link A ───────▶│  group (implements link.Conn)       │──────▶ station.Master
  link B ───────▶│  one active, one standby            │
                 └─────────────────────────────────────┘
```

Invariants (asserted in tests, not just documented):

1. At most one plane is active at any instant.
2. Only the active plane may start data transfer, interrogate or send commands.
3. No point value from before failover is published until re-interrogation completes.
4. Failover is rate-limited (`Tdwell`, `TminGap`) and requires `N` consecutive failures.

Failover sequence: quiesce the active plane → freeze the inbound queue → close or demote
it → `Start` the standby → re-run initialisation through the injected callback (D12) →
publish a refresh event. Values are tagged with a generation; the store replaces the
generation atomically instead of merging point by point.

Documented defaults (all configurable, none compiled in): `N = 3` consecutive failures,
`Tstale = 90 s`, `Tprobe = 20 s`, `Tdwell = 30 s`, `TminGap = 60 s`. They are starting
points for field tuning, not protocol requirements.

The enforced order, the invariant list, the L1–L4 criteria and the phase/event table
live in the package doc of `redundancy`, next to the code that implements them
(`go doc github.com/gythialy/g60870/redundancy`), and the defaults are constants in
`redundancy/policy.go`; this section does not restate them. There is no wall-clock
failover figure to publish either: the group takes an injectable clock and the tests
drive it with a fake one, so what is measured and asserted is ordering — exactly one
switchover per `N` consecutive failures, none inside `TminGap`, initialisation run
exactly once per switchover — rather than elapsed time.

---

## 11. Capture

```
protocol goroutine ──┬──▶ socket
                     │
                     └─(copy ≤255 B + publish seq)─▶ ring ──▶ writer goroutine ──▶ file
                          never blocks                bounded        formats + fsync
```

- Ring slots are preallocated with a published sequence number; the producer advances a
  CAS counter and stores the sequence last. A slot overwritten before the writer read it
  is detected by a sequence mismatch and counted as dropped.
- Off: one atomic load. On: one memcpy plus a CAS. Target ≤200 ns/frame, zero
  allocations, verified by `-benchmem`.
- The recorder is called at the wire boundary with the original bytes, so frames that
  fail to decode are still recorded — those are the ones field engineers need.
- Files are self-describing (magic, version, profile, link identity) and rotate on size
  and time. Disk full degrades to dropping with a warning event; it never fails the link.
- Replay feeds records back through the decoder or a simulated link.

---

## 12. Configuration

```go
type Profile struct {
    COTLen, CALen, IOALen int
    T0, T1, T2, T3        time.Duration
    K, W                  int
    Port                  int
    LinkAddrLen           int
    Mode                  Mode
    MaxRetries            int
    RequireCAHighZero     bool
}
```

- `profile.IEC104`, `DL5104`, `IEC101`, `DL5101` are values; `With` returns a copy.
- `Validate` rejects cross-field violations (`t2 >= t1`, `t3 < t1`, `w > k`) and
  out-of-range values (field widths, `t1`, link address length, port) at construction,
  naming the offending field and value in the message.
- Resolution order is defaults → file → explicit override; a conflict reports the field
  and all three values. Unknown fields are an error by default.
- No package may embed a protocol default. The review checklist for T3 explicitly greps
  for numeric literals (15000, 20000, 2404) outside `profile`.

---

## 13. Concurrency and lifecycle

| Goroutine | Count | Owns |
| --- | --- | --- |
| link state machine | 1 per link | all protocol state |
| link reader | 1 per link | the read side of the transport |
| link writer | 1 per link | the write side, flush ordering |
| outstation dispatcher | 1 per outstation | ASDU handling, event emission |
| capture writer | 1 per recorder | file formatting and IO |
| reconnect supervisor | 0..1 per master | backoff and re-init |

= four goroutines per link (five with capture), which bounds memory per idle connection.

Shutdown rules: `Close` is idempotent, cancels the context, closes the transport, waits
for the goroutines and only then reports `LinkDown`. Timers are stopped before the
final event is emitted, so no timer can fire into a closed link. `goleak` runs in every
package test.

---

## 14. Errors, logging, observability

```go
var (
    ErrClosed, ErrStopped, ErrTimeout, ErrStandby error
    ErrChecksum, ErrShortFrame, ErrBadLength, ErrUnknownType error
    ErrSequenceAddr, ErrWindowFull, ErrNotPermitted error
)

type ProtocolError struct {
    Layer  string // "iec", "apci", "ft12"
    Fault  string
    Cause  COT
    Detail string
}
```

- Callers classify with `errors.Is`; context (which frame, which step) comes from
  `errors.As` on `ProtocolError` or `InitError`.
- Logging uses `log/slog` with per-link attributes (`proto`, `role`, `addr`). Secrets and
  keys are never logged; TLS errors log the verification result, not the material.
- Frame trace reuses the capture channel, so a blocked terminal cannot stall a link.
- `Stats` counters are atomic and read without locking.

---

## 15. Performance architecture

| Path | Budget | Mechanism |
| --- | --- | --- |
| Single-object encode | 0 allocs, ≤500 ns | preallocated buffer, no interface boxing on write |
| Frame codec (APCI/FT1.2) | ≤200 ns | cursor arithmetic, no reflection |
| Capture on | ≤200 ns, 0 allocs | ring slot copy, no formatting in producer |
| Per-link throughput | ≥20k ASDU/s | one writer, batch flush, no per-frame allocation |
| Idle link memory | ≤64 KB | fixed buffers, no per-frame growth |

The budgets above are the contract; the measured values against them are committed in
[`performance-baseline.md`](./performance-baseline.md), which is the single home of
those numbers. As measured there: APCI frame parse and append are 2.4–4.2 ns per frame
at zero allocations, `(*ASDU).AppendTo` encodes without allocating, and `DecodeArena`
decodes without allocating.

Decoding is where the trade-off lives, and it is stated in §5.5: `DecodeArena` is the
zero-allocation path, `DecodeInto` allocates one boxed object per information object by
design (D2), and `Decode` allocates the object slice as well. Keeping an arena alive is
the caller's choice, not a hidden global, and the arena's lifetime rule is the price of
that choice.

---

## 16. Test architecture

```
              ┌──────────────────────────────┐
   T13 perf   │ benchmarks, benchstat        │
              ├──────────────────────────────┤
       T7     │ examples smoke (CI)          │
              ├──────────────────────────────┤
   T6, T11    │ scripted peer, fault injection│
              ├──────────────────────────────┤
   T4, T5     │ state machine, fake clock     │
              ├──────────────────────────────┤
   T1-T3      │ vectors, negative cases, fuzz │
              └──────────────────────────────┘
```

- **Fake clock**: `Clock` returns a timer the test advances explicitly. No `time.Sleep`
  in state-machine tests; a sleeping test is rejected in review.
- **Scripted peer**: a goroutine that reads expected bytes and writes scripted responses,
  so a test can assert "the link sent exactly these bytes in this order".
- **PTY**: 101 end-to-end without hardware; timing assertions are skipped when PTY is
  unavailable rather than silently passing.
- **Fuzz**: one target per parser, each seeded from literal frames written in the test
  rather than from the vector corpus, because a seed has to be a well-formed or
  deliberately malformed byte string and not an ASDU:
  `FuzzDecode` in [`iec/fuzz_test.go`](https://github.com/gythialy/g60870/blob/main/iec/fuzz_test.go) (ASDUs; a frame it accepts
  must re-encode and decode again to the same type and object count),
  `FuzzParse` in [`apci/frame_test.go`](https://github.com/gythialy/g60870/blob/main/apci/frame_test.go) (any APCI octets; an
  accepted frame must re-encode to exactly the bytes it came from) and
  `FuzzReadFrame` in [`ft12/fuzz_test.go`](https://github.com/gythialy/g60870/blob/main/ft12/fuzz_test.go) (FT1.2 octets, same
  re-encode rule). `make fuzz` runs whatever `go test -list '^Fuzz'` finds, so a target
  added to a package is picked up without a change here.
- **Invariants** are asserted directly: one active plane, no value published before
  refresh, no goroutine after `Close`.

---

## 17. Security

| Surface | Measure |
| --- | --- |
| 104 transport | Optional TLS with server and client certificates; refusal reason reported |
| Recorded traffic | Files are `0600`; a record contains control commands |
| Logs | No credentials, keys or full frame dumps at info level |
| Telecontrol | Select-before-operate enforced unless explicitly configured otherwise |
| Input | Every length is validated before allocation; the fuzz targets' seed corpus runs on every CI run as ordinary tests, and `make fuzz` runs them for real (`FUZZTIME`, default 30 s) |

IEC 62351 (end-to-end security above TCP) is out of scope; the TLS hook is the boundary
where it would attach.

---

## 18. Evolution

- `v0.x` until both protocols and the station layer are accepted; breaking changes ship
  with a note in the issue that motivated them.
- Extension points are the contract: type registry, transport (`io.ReadWriter`), policy
  values, logger/metrics hooks. Anything else may change.
- Profiles are data, so adding a regional profile never touches protocol code.
- Deprecation policy starts at `v1.0`.

---

## 19. Decisions and remaining open questions

Resolved:

| Question | Decision |
| --- | --- |
| Zero-allocation decoding | Encode is 0 alloc; `DecodeArena` is 0 alloc; `DecodeInto` allocates one boxed object per object by design; convenience `Decode` adds the object slice (§5.5) |
| 101 control-field bit order | Frozen against Q/CSG110007-2012 表 3 in `ft12/control_test.go`, both directions, every bit combination (§8.2) |
| Redundancy defaults | `N=3`, `Tstale=90s`, `Tprobe=20s`, `Tdwell=30s`, `TminGap=60s`, all configurable (§10) |
| Coverage threshold | 80% per package, 90% branch coverage for apci/ft12/station state machines |
| Benchmark gate | Advisory for the first two releases, blocking afterwards |
| CSG extension types | Extension point only (F1.7); implementation waits for sample frames |

Still open:

1. CSG extension type IDs and encodings (planned-value curve, clock deviation) — needed
   only if the extension is implemented; sample frames required first.

---

## 20. CI pipeline

| Job | Runner | Purpose |
| --- | --- | --- |
| `changes` | ubuntu | Decides once whether code changed; the single source of path filtering |
| `lint` | ubuntu | golangci-lint v2 from a prebuilt binary |
| `test` | ubuntu | `go vet`, `go test -race` with coverage |
| `ci` | ubuntu | Aggregate gate; the only check branch protection should require |

Path filtering lives in `changes`, not in `on.paths-ignore`: a workflow skipped by
`paths-ignore` never reports its checks, so a required check stays pending and blocks
the merge. The aggregate `ci` job always runs and passes when the heavy jobs were
skipped on purpose.

Pull requests cancel superseded runs; `main` never cancels, so every commit that could
become a release is verified in full.
