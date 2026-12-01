# API and SDK design proposal (g60870)

> Status: proposal. Nothing here is implemented yet; this document is the contract
> to review before code lands. Companion: `architecture.md` (how it is built),
> `feature-breakdown.md` (what ships).

## 1. Problem

Today the public surface is flat: every caller assembles `apci.Dial` + `station.NewMaster`
+ `capture.NewRecorder` + `redundancy.NewGroup` + supervisor by hand. That is correct
and flexible, but the 80% case (one master, one outstation, optional redundancy)
requires ~40 lines of wiring that every user copies. At the same time the low-level
surface (`iec.Decoder`, `apci.Frame`, `ft12.Bus`) must stay reachable for users who
need byte-exact control, custom transports or non-standard profiles.

Goal: **SDK covers the common case in a few lines; the API underneath stays fully
customisable and never hides a knob.**

## 2. Three tiers

```
Tier 3  iec / link / apci / ft12 / capture / redundancy / profile
        raw codec, framing, transport contract — full control, no defaults

Tier 2  station (Master, Outstation, Store, Queue, Supervisor)
        semantics on top of a link.Conn — protocol-agnostic

Tier 1  sdk (new package)  ← this proposal
        one-liner constructors that wire Tier 2 + Tier 3 with sensible defaults
```

Rules:

1. Tier 1 is **pure composition** of Tier 2/3. It adds no new behaviour, no new
   state machine, no new goroutine. If a feature is not expressible in Tier 2/3,
   it does not belong in Tier 1.
2. Tier 1 never hides a Tier 2/3 option. Every option it sets has a documented
   escape hatch: pass your own `link.Conn`, your own `capture.Recorder`, your own
   `profile.Profile`, or drop to Tier 2 entirely.
3. Tier 1 is optional. `go build ./...` must still pass with `sdk/` deleted.

## 3. Tier 1 shape (proposed)

```go
package sdk

// Master: dial + station + (optional) capture + (optional) redundancy + supervisor.
func NewMaster(ctx context.Context, addr string, opts MasterOptions) (*Master, error)

type MasterOptions struct {
    Profile   profile.Profile   // default profile.IEC104
    Logger    *slog.Logger      // default slog.Default()
    Recorder  *capture.Recorder // nil = off (capture is nil-tolerant everywhere)
    Redundancy *RedundancyOptions // nil = single plane
    Supervisor *SupervisorOptions // nil = off
    Clock     apci.Clock         // nil = apci.SystemClock()
    // Escape hatches:
    Dialer    func(context.Context, string, apci.Options) (*apci.Conn, error) // nil = apci.Dial
    Conn      link.Conn          // if set, Dialer/addr are ignored
}

type Master struct { /* embeds *station.Master + link.Conn + lifecycle */ }
func (m *Master) Start(ctx context.Context) error   // STARTDT, interrogation, clock sync
func (m *Master) Stop(ctx context.Context) error
func (m *Master) Conn() link.Conn
func (m *Master) Station() *station.Master
```

```go
func NewOutstation(l link.Conn, opts OutstationOptions) (*Outstation, error)
type OutstationOptions struct {
    Profile profile.Profile
    Logger  *slog.Logger
    // point registration helpers
    Points []station.Point
}
func (o *Outstation) Run(ctx context.Context) error
```

```go
type RedundancyOptions struct {
    SecondaryAddr string
    Policy        redundancy.Policy // default: cold standby, probe off
    Initialise    func(context.Context, link.Conn) error // default: station initialisation
}
```

## 4. Ergonomics to add in Tier 2 (not only Tier 1)

These are the gaps that make Tier 1 necessary; fixing them in Tier 2 benefits
everyone:

1. **`station.Master.Start(ctx)`** — already exists as a documented sequence
   (STARTDT, interrogation, clock sync). Make it a single method with a
   configurable order and timeouts via `MasterOptions.InitSteps`.
2. **`station.Outstation.Run(ctx)`** — block until ctx is cancelled, draining
   events and applying changes; today callers write this loop themselves.
3. **Capture auto-wiring** — `apci.Options{Recorder}` and `ft12.Options{Recorder}`
   already accept a recorder; document and test the nil case (already nil-tolerant).
   Add `capture.RecorderFromDir(dir)` convenience.
4. **Redundancy wrapping helper** — `redundancy.Wrap(primary, secondary, policy)`
   returning `link.Conn`, so station code is identical with/without redundancy
   (D8) and the caller does not touch `Group` internals.
5. **Profile override ergonomics** — `profile.With(...)` is already functional;
   add `profile.MustValidate` and a `Validate()` error on `Profile` so bad
   profiles fail at construction, not at first frame.
6. **Sentinel error classification** — `errors.Is(err, link.ErrTimeout)` already
   works; add `ProtocolError.Is(target)` so `errors.Is(err, apci.ErrBadLength)`
   keeps working through wrapping.

## 5. Extension points (must remain reachable)

| Concern | Hook |
| --- | --- |
| Custom transport | `apci.NewConn(rw, opts)` / `ft12.NewBus(rw, opts)` accept any `io.ReadWriter` |
| Custom clock | `apci.Options.Clock` (tests advance time) |
| Custom capture sink | `capture.Sink` interface + `capture.NewRecorder(opts, sinks...)` |
| Custom TypeID codec | `iec.Register(typeID, codec)` / `sdk.RegisterExtension` — see [extension frames](extension-frames.md) |
| Custom profile | `profile.Profile{...}` + `Validate()` |
| Custom redundancy policy | `redundancy.Policy` struct (all fields public) |
| Custom logging | `*slog.Logger` on every Options struct |
| Custom initialisation order | `MasterOptions.InitSteps []InitStep` |

No global state except the TypeID registry (which is append-only and safe for
concurrent registration during `init()`).

## 5.5 Field-length and byte-order configuration

IEC 60870 regional profiles differ in how many bytes the cause-of-transmission,
common address and information-object address occupy (1 or 2). The API must make
this a first-class, overridable setting rather than a compile-time constant:

- `iec.FieldLengths{COT, CA, IOA int}` is the single source of truth; every
  encoder/decoder takes it (or a `profile.Profile` that carries it).
- Every Options struct (`apci.Options`, `ft12.Options`, `station.MasterOptions`,
  `station.OutstationOptions`, `sdk.MasterOptions`) embeds `Fields iec.FieldLengths`
  **and** `Profile profile.Profile`. Resolution order: explicit `Fields` (if
  non-zero) overrides `Profile.Fields`; if both are zero, `profile.IEC104` /
  `profile.IEC101` defaults apply. This gives "default value, overridable".
- `profile.WithFields(cot, ca, ioa)` remains the declarative way; `Fields` on
  Options is the imperative escape hatch for callers that build a profile at
  runtime.
- Byte order is fixed by the standard (little-endian on the wire) and is **not**
  configurable; only field *lengths* are. Exposing an endianness knob would
  invite non-standard frames, so it is deliberately absent. If a caller truly
  needs a different byte order, they drop to Tier 3 and encode raw bytes.
- Validation: `Profile.Validate()` (and `iec.FieldLengths.Validate()`) reject
  zero or out-of-range lengths at construction, so a bad override fails fast
  instead of producing a corrupt frame.

## 6. What Tier 1 must NOT do

- No hidden goroutines beyond those Tier 2/3 already spawn.
- No retries beyond `Supervisor` (which is opt-in).
- No default timeouts other than the profile's.
- No reflection, no code generation, no `interface{}` in public signatures.
- No new exported types that duplicate `station.Master` etc.; embed them.

## 7. Migration / compatibility

- All existing packages keep their import paths and signatures. Tier 1 is additive.
- `README` "Usage" snippets (currently marked "do not compile") become real,
  compilable examples in `examples/` once Tier 1 lands, and CI compiles them (D14).
- `go.mod` module path unchanged.

## 8. Acceptance criteria (for the implementation, not this doc)

1. `examples/104-pair` and `examples/101-pair` rewritten against Tier 1, still
   compiled by `make examples` and smoke-tested by `go test ./...`.
2. A new example `examples/sdk-master` and `examples/sdk-outstation` build and run
   end to end over `net.Pipe` without hardware.
3. `Master.Start` / `Outstation.Run` / `redundancy.Wrap` covered by tests.
4. `go doc github.com/gythialy/g60870/sdk` renders a complete, readable reference.
5. No regression: `make test-race`, `make cover-gate`, `make lint`, `make bench-gate`,
   `make fuzz` all green; coverage floors unchanged.
6. API review (this document) approved before any code is written.

## 9. Open questions

- Should Tier 1 live in `sdk/` or as constructors in `station/` (e.g.
  `station.NewMasterFromAddr`)? Separate package keeps `station` focused on
  semantics; constructors in `station` avoid a new import. **Recommendation:
  separate `sdk/` package**, because it composes across packages.
- Should `Master.Start` be blocking or return after STARTDT? **Recommendation:
  blocking until initialisation completes or ctx cancels**, matching today's
  documented sequence.
- Redundancy default: cold or warm standby? **Recommendation: cold** (current
  default), warm only when `RedundancyOptions.Warm = true`.

---

Approval needed before implementation. Reply with the items you want changed or
"approved" to proceed.
