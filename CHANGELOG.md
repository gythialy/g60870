# Changelog

Notable changes per release, newest first. The library is pre-1.0: a `v0.x` release may
change the API without a deprecation cycle, and any such change is described in the
section for the release that contains it. Design rationale for the behaviour below is
in [`docs/design/architecture.md`](docs/design/architecture.md); measured performance
is in [`docs/design/performance-baseline.md`](docs/design/performance-baseline.md).

## v0.2.1 — 2026-12-02

Interoperability release. A third-party peer disagrees with this library in three
places, and all three are fixed: a controlled station no longer starts STARTDT, the
system types no longer carry an address they do not have, and a parameter carries its
value before its qualifier. Decoding accepts both spellings of the system address, so a
station talks to lib60870 and to go-iecp5; `EncodeOptions.SystemIOA` picks the one the
peer needs. The e2e suite now drives a real go-iecp5 client and server, in both
directions.

### Added

- `iec`: `EncodeOptions`, `ASDU.EncodeWith` and `ASDU.AppendToWith`, plus
  `station.MasterOptions.Encode` and `OutstationOptions.Encode`. A system element
  carries no information object address and lib60870 sends none; go-iecp5 writes
  one for every type and its decoder requires it. The standard form stays the
  default, and `EncodeOptions.SystemIOA` emits the form a go-iecp5 peer can read
  (issue #85).

### Fixed

- `station`: a counter interrogation collects only its own exchange. A
  spontaneous `M_IT_NA_1` that arrives while the answer is in flight — a
  freeze-and-reset emits one — was kept as part of the answer, so a read after
  the freeze reported the running zero next to the frozen value (issue #93).
- `iec`: `P_ME_NA_1`/`NB`/`NC`/`P_AC_NA_1` keep their information object address
  (issue #89). They were swept into the addrless set with the system types, which
  left a station unable to tell one parameter from another.
- `iec`: the parameter types `P_ME_NA_1`/`NB`/`NC` carry the value first and the
  qualifier of parameter last (§7.3.5). The library wrote and read the qualifier
  first, so a lib60870 or go-iecp5 peer saw the value and the qualifier exchanged
  (issue #90).
- `iec`: the system types no longer carry an information object address.
  `M_EI_NA_1`, `C_IC_NA_1`, `C_CI_NA_1`, `C_CS_NA_1`, `C_TS_NA_1`, `C_RP_NA_1`,
  `C_CD_NA_1` and `C_TS_TA_1` define none, so an ASDU of those types was three
  octets too long and a conforming peer's frame (lib60870's interrogation
  termination) was dropped. Encoding emits the standard form; decoding accepts
  both it and the address-bearing form go-iecp5 still writes. `C_RD_NA_1` and the
  parameter types keep their address, which names the object (issue #85).
- `apci`, `station`: a controlled station no longer sends STARTDT act. IEC
  60870-5-104 §5.5 makes STARTDT the controlling station's job, and a conforming
  master ignores an act it did not ask for, so the link went quiet and the master
  timed out. `apci.Options.Passive` and `apci.Conn.SetPassive` mark a session as
  the controlled side: `Start` returns once the transport is up and data transfer
  begins on the master's act. `station.NewOutstation` declares it for a link that
  supports it, `Outstation.flush` holds the queue until the link is transferring
  instead of dropping `M_EI_NA_1` into `ErrStopped`, and `redundancy` starts a
  plane before sending on it instead of assuming an up link is transferring
  (issue #84).

## v0.2.0 — 2026-12-01

Second release. Counter freeze and reset through C_CI_NA_1, refusals reported at the
frame instead of at T1, streamed file transfer with files named by their NOF, and a link
layer that can carry a two-octet address.

### Added

- `station`: counter freeze and reset. `CounterInterrogate` sends the QCC freeze
  qualifier instead of refusing it, and the outstation keeps a per-counter frozen
  snapshot: FRZ 1 freezes, 2 freezes and clears the running counter, 3 clears it,
  and a read reports the snapshot until the next freeze or reset. `CounterQualifier`,
  `CounterRequest` and `CounterFreezeQualifier` describe the octet, whose bits 1-6
  are RQT and bits 7-8 FRZ.
- `station`: `Master.DownloadFileTo` streams a download into an `io.Writer` and
  `Master.UploadFileFrom` streams an upload from an `io.Reader`, both one segment at
  a time, with a per-segment progress callback on the upload. `DownloadFile` and
  `UploadFile` stay as in-memory wrappers.
- `station`: `ErrFileGap` names a section that delivered fewer octets than the far
  side announced — the shape a dropped frame takes from the master's side.

### Changed

- `station`: `ErrBadQCC` now names a reserved RQT (6..63); the previous guard refused
  every qualifier in `0xC0`, i.e. all three freeze and reset requests.
- `station`: file names travel as numbers. `FileEntry` carries `NOF`, and
  `FileProvider.Read`/`Write` take the NOF instead of a string: the file types have
  no textual name on the wire, so the old `name` argument went nowhere and the
  outstation listed position numbers and wrote uploads as `"upload"`.
- `station`: `UploadFile` no longer takes a `name` argument, which it never
  transmitted. The outstation queue default is 16384 frames instead of 1024, which
  is what a 2 MB file at the default segment size needs.
- `ft12`: the link address width comes from the line configuration. `Frame.Addr` is
  a `uint16` and `Frame.AddrLen` (one by default, two allowed) decides how many
  octets it takes on the wire, so the length octet and the checksum follow the
  width. `Options.AddrLen`, `OptionsFromProfile` and `Bus.AddrLen` carry it, and
  `ReadFrameWidth` decodes at a width; `ReadFrame` stays the one-octet form.
  `Checksum` takes the address and its width, and an address that does not fit is
  `ErrAddrOutOfRange` instead of being narrowed to the broadcast octet.
- `profile`: `IEC101` ships a one-octet link address, the standard's default. It
  named two octets while the codec could only produce one — a preset the link layer
  could not encode. Two-octet addresses are still available through `LinkAddrLen`.

### Fixed

- `station`: a refused file step returns instead of timing out. `collectFile` now
  ends on any negative answer, so a refusal — which travels as the negative form of
  whichever call was sent, `F_SC_NA_1` included — is reported as `ErrFileRefused`
  (also matching `ErrFileTransfer`) with the cause named. The select, section,
  directory and upload steps all use it.
- `station`: a negative answer ends an activation wait. The master now treats causes
  44-47 and ACT_TERM as answers to `SetParameter`, `ActivateParameter`, `UploadFile`,
  `Read`, `Interrogate`, `CounterInterrogate` and the commands, so a refused request
  returns `ErrRefused` naming the cause instead of burning the T1 timeout. The
  negative-confirmation branch that was unreachable for a refusal now runs.

## v0.1.0 — 2026-12-01

First release. One application layer shared by the two protocols, an IEC 60870-5-104
and an IEC 60870-5-101 link layer, a station layer for both roles, dual-network
redundancy, non-blocking frame capture, and a committed performance baseline.

### Added

**Application layer (`iec`)**
- Type IDs 1–127 with their categories and names, and private or extension types
  128–255 through a registration hook that refuses to redefine a standard type.
- Cause of transmission with originator and test bits, plus configurable COT, CA and
  IOA field widths for regional profiles.
- Zero-copy decoder with sticky errors and an encoder that writes into a caller-supplied
  buffer and reports the length used.
- Quality descriptors, `CP16Time2a`/`CP24Time2a`/`CP56Time2a` time tags, and the monitor
  and control information object types of the two protocols.
- SQ=0 and SQ=1 in both directions: a sequence decodes to consecutive objects with the
  flag preserved, and re-encoding refuses a discontinuity instead of writing a corrupt
  IOA sequence.

**Link contract (`link`)**
- `Conn`, `Event`, `SendOptions`, `State` and `Stats`: one interface for 101 and 104, so
  the station layer never learns which protocol it is driving.

**IEC 60870-5-104 (`apci`)**
- I/S/U frames, 15-bit sequence numbers modulo 32768, k/w windows, and t0/t1/t2/t3 on an
  injectable clock.
- STARTDT/STOPDT/TESTFR; a fresh connection stays stopped and a send is refused until
  STARTDT is confirmed.
- Resynchronisation on a byte stream that loses framing, counted per skip.
- Policies for sequence gaps, unknown type IDs and drops, validated once at
  construction rather than re-read per frame.
- Dial and listen with optional TLS, including client certificate authentication.

**IEC 60870-5-101 (`ft12`)**
- FT1.2 single-character, fixed and variable frames with the MOD-256 checksum; the
  maximum frame length follows the baud rate (60/100/200/255 octets at 300/600/1200 and
  above).
- One physical bus multiplexed into a logical link per station address, so multi-drop
  stations do not leak into the station layer.
- Unbalanced primary: reset, FCB toggling with duplicate-safe retries, class 1 and
  class 2 polling, status polling after repeated failure, and round-robin fairness so a
  dead station cannot consume the polling budget.
- Unbalanced secondary: class 1 and class 2 queues, ACD/DFC signalling, repeat-on-
  duplicate and broadcast without acknowledgement.
- Balanced mode, with a frame count bit per direction and frame-gap arbitration.
- A pseudo-terminal simulator that reports whether a kernel PTY is behind the pair and
  falls back to `net.Pipe`, with the fallback reason, when the platform has none.

**Station layer (`station`)**
- Point store with interrogation-group membership, snapshot reads that take no lock
  across IO, and change notification over a bounded channel.
- Station and group interrogation with SQ=1 packing, and rejection of an overlapping
  interrogation with the standard reason instead of interleaved answers.
- Telecontrol select/execute/terminate with deadlines and negative confirmations for a
  mismatch or a non-controllable point, plus a direct-execute mode.
- Clock synchronisation with accept and record-only policies.
- Weighted priority queue for event and SOE upload.
- Reconnect supervisor with capped backoff, bounded attempts, and an injectable sleep and
  jitter source so the schedule is testable.
- Exported `Send` and `Exchange` for arbitrary ASDUs, plus `Read`, `CounterInterrogate`,
  `SetParameter`, `ReadParameter`, `ActivateParameter`, `FileDirectory`, `DownloadFile`
  and `UploadFile`.
- Outstation answers `C_RD_NA_1`, `C_CI_NA_1`, `P_ME_*` and `P_AC_NA_1`; the counter
  interrogation honours the QCC group bits.
- `ObjectView` snapshot and CSV export with per-object quality, timestamp and last COT.
- `FileProvider` interface and in-memory file transfer backend.

**Redundancy (`redundancy`)**
- A dual-network group that implements `link.Conn`: two planes, one active, one cold or
  warm standby, so station code is identical with and without redundancy.
- Switch criteria L1–L4 (send failure, N probe failures, staleness, operator force), each
  named in the transition event.
- Anti-flap: `N` consecutive failures, `Tstale`, `Tdwell` and `TminGap`, all evaluated on
  an injectable clock.
- A switchover that freezes the outbound gate, bumps a generation so late frames from the
  demoted plane are dropped, runs the initialisation hook exactly once, then resumes; a
  demoted plane cannot send.
- Recovery after both planes went down, and a failed promotion that keeps the previous
  session rather than costing it.

**Capture (`capture`)**
- A non-blocking side tap: the protocol goroutine copies the wire bytes into a
  sequence-numbered ring and counts drops, so a slow disk degrades recording and never
  the link.
- Self-describing record files with a CRC per record, rotation by size and age, and a
  bounded number of retained files.
- Replay over a rotated directory in sequence order.
- A trace sink that renders decoded ASDUs and falls back to hex for PDUs it cannot
  decode.
- `Filter` on both the write side and replay: CA, IOA, COT, TypeID and Category combine
  with AND; undecodable frames are kept.

**Trace (`trace`)**
- Layered field trace for IEC 104 and IEC 101: APCI/FT 1.2, ASDU header, information
  object and information element, each with absolute offset, length, raw octets and a
  rendered value. Offsets cover the frame exactly.

**Configuration (`profile`)**
- IEC 60870-5-104, DL/T 634.5104, IEC 60870-5-101 and DL/T 634.5101 parameter sets.
- Option functions that return a modified copy, and `Validate`, which rejects
  cross-field violations (`t2 >= t1`, `t3 < t1`, `w > k`) and out-of-range field widths,
  `t1`, link address length and port at construction, naming the field and the value.

**Tests and examples**
- End-to-end tests that drive 104 through the station layer over a real socket, with the
  capture tap enabled at both ends and its trace asserted, and 101 over a
  pseudo-terminal — skipped, not silently passed, on a platform without a PTY.
- A pseudo-terminal simulator, so 101 framing, turnaround and frame-gap behaviour are
  exercised in CI without hardware.
- Four runnable examples — a 104 master/outstation pair, a 101 pair over a simulated
  serial line, a redundancy demo over two 104 planes, and a capture/replay demo — each
  self-contained on loopback and compiled with the rest of the tree.
- A fuzz target for the APCI frame parser, and benchmarks for the ASDU codec, the APCI
  frame codec and the capture tap.
- State-machine tests on a fake clock, so no test sleeps.

**Operations**
- A committed performance baseline: the command, the Go version and ns/op, B/op and
  allocs/op per benchmark, with the gate status of each path recorded honestly.
- CI where one `changes` job decides path filtering, lint and test run in parallel, and
  an aggregate `ci` job is the only check branch protection needs. Pull requests cancel
  superseded runs; `main` never cancels.

### Changed

- The ASDU encoder no longer allocates: a registered extension type takes a separate
  append path, so the interface call through the registry can no longer make the
  encoder escape to the heap.
- Field widths come from a profile value; the examples no longer read field-length
  presets out of `iec` directly.
- Failures are classified by sentinel error and `ProtocolError{layer, fault, detail}`
  rather than by matching error strings.
- The 101 control field is frozen against the guideline table as literal octets in
  `ft12/control_test.go`, both directions and every bit combination, so a transposed
  control field fails a test instead of a commissioning.

### Known limitations

- **Experimental.** There is no usable release. The API changes without notice and
  nothing here should be connected to a production SCADA system.
- **No serial port driver and no serial gateway.** `transport/serial` ships the
  pseudo-terminal simulator only, and `ft12` takes an `io.ReadWriter`, so a serial line
  is driven through whatever implements that interface — the port itself and the raw-TCP
  gateway described in the design document are not in this release.
- **Decoding is not free.** One information object is boxed on the heap per object,
  because `iec.Object` is a sealed interface; a time-tagged object allocates its
  `CP56Time2a` tag as well, and `File` and `Raw` payloads are copied out of the frame
  buffer. Encoding and APCI frame parse/append allocate nothing; the decode paths, and
  how far each is from zero, are stated per path in the performance baseline.
- **Not implemented:** IEC 60870-5-102, -103 and -6, IEC 61850, IEC 62351 (the TLS hook
  is the boundary where it would attach), GUI tooling, and business data modelling such
  as engineering units and alarm processing.
- **CSG extension types** (planned-value curve, clock deviation) are an extension hook
  only; their encodings wait for sample frames.
- **The committed baseline covers the 104 codec and the APCI frame codec only.** The
  FT1.2 codec and the end-to-end throughput, latency and memory numbers have no
  committed baseline yet; the capture tap is benchmarked in the tree but not recorded in
  the baseline document.
- **The module is not published.** `go get github.com/gythialy/g60870` names the
  intended import path; `internal/buildinfo.Version` reports `dev` unless it is set at
  link time.
