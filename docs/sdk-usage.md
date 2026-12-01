# SDK usage (g60870)

**English** | [简体中文](sdk-usage.zh-CN.md)

The `sdk` package is Tier 1: it composes the lower-level packages into ready-to-use
masters and outstations. It adds no new behaviour; every option has an escape hatch
to the underlying package.

## IEC 104 master

```go
m, err := sdk.NewMaster(ctx, "192.0.2.10:2404", sdk.MasterOptions{
    Profile: profile.DL5104,
    CA:      1,
    OnASDU:  func(a *iec.ASDU) { log.Printf("%s CA=%d", a.Type, a.CA) },
})
if err != nil { return err }
defer m.Stop(ctx)
if err := m.Start(ctx); err != nil { return err }
```

## Controlled station (outstation)

```go
o, err := sdk.NewOutstation(conn, sdk.OutstationOptions{
    Profile: profile.DL5104,
    CA:      1,
    Points:  []station.Point{{IOA: 1, Kind: station.KindSingle, Group: 1}},
})
if err != nil { return err }
defer o.Stop(ctx)
go func() { _ = o.Run(ctx) }()
```

## Escape hatches

- `MasterOptions.Conn` / `Dialer`: bring your own link or dial function.
- `MasterOptions.Redundancy`: two-plane redundancy via `redundancy.Wrap`.
- `MasterOptions.Supervisor`: reconnect supervisor.
- `MasterOptions.Clock` / `Logger` / `Recorder`: inject clock, logger, capture.
- Drop to Tier 2 (`station.NewMaster`) for full control.

## Field lengths

```go
// profile default
opts.Profile = profile.DL5101
// or explicit override
opts.Fields = iec.FieldLengths{COT: 1, CA: 2, IOA: 2}
```

Zero values resolve from the profile; invalid values fail at construction.
## Extension frames

Private and vendor ASDU types (128–255) use the same link and header. Register a
codec before constructing the master or outstation:

```go
// Opaque: preserve the payload byte for byte.
if err := sdk.RegisterRawExtension(200); err != nil { return err }

// Typed: decode into your own struct.
if err := sdk.RegisterExtension(201, iec.Codec{
    Decode: func(d *iec.Decoder, addr uint32, _ iec.FieldLengths) (iec.Object, error) {
        return &vendorValue{IOA: addr, Raw: d.U16()}, d.Err()
    },
    Encode: func(e *iec.Encoder, o iec.Object) error {
        e.U16(o.(*vendorValue).Raw)
        return nil
    },
}); err != nil { return err }
```

`Object` requires `Addr() uint32` and the exported `IECObject()` marker.
See [extension frames](design/extension-frames.md) for the full contract.
