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

## Client operations

```go
// One information object.
a, err := m.Read(ctx, 6001)

// Counter interrogation. QCC carries RQT in bits 1-6 and FRZ in bits 7-8:
// CounterQualifier(CounterGeneral, CounterFreeze) freezes, ...CounterRead
// reads the frozen snapshot, ...CounterReset clears it.
answers, err := m.CounterInterrogate(ctx, station.CounterQualifier(station.CounterGeneral, station.CounterRead))

// Parameters 110-113.
err = m.SetParameter(ctx, 24575, iec.ParameterValue{Kind: iec.KindFloat, F: 12.5})
p, err := m.ReadParameter(ctx, 24575)
err = m.ActivateParameter(ctx, 24575, 2)

// File transfer 120-127. The streaming forms never hold the file: DownloadFileTo
// writes each segment to w as it arrives, UploadFileFrom reads one at a time.
dir, err := m.FileDirectory(ctx, 0)
data, err := m.DownloadFile(ctx, 0) // whole file in memory
err = m.UploadFile(ctx, 0, data)
err = m.DownloadFileTo(ctx, 0, file)                        // segment by segment
err = m.UploadFileFrom(ctx, 0, size, r, func(sent int) {})  // segment by segment
```

## Information object view

```go
for _, o := range outstation.Snapshot() {
    log.Printf("ca=%d ioa=%d type=%s quality=%s cot=%d", o.CA, o.IOA, o.Type, o.Quality, o.COT)
}
if err := outstation.WriteCSV(w); err != nil { return err }
```

## Capture filter

```go
rec, err := capture.NewRecorder(capture.Options{
    Filter: &capture.Filter{CA: 1, Types: []iec.TypeID{iec.MSPNA1}, Fields: profile.DL5104.Fields()},
}, sink)
```

## Field trace

```go
fields, err := trace.Frame(pdu, trace.Proto104, profile.DL5104.Fields())
// Each field carries Layer, Name, Offset, Length, Raw and Value.
```

## Outstation file backend

```go
type files struct{ /* List, Read, Write */ }

o, err := sdk.NewOutstation(conn, sdk.OutstationOptions{
    Profile: profile.DL5104,
    CA:      1,
    Files:   files{},
})
```

The outstation answers `C_CI_NA_1`, `P_ME_*`, `P_AC_NA_1` and the file transfer
types 120–127. A nil `Files` answers file requests with COT 47.

## Notes

- A refused request returns as soon as the refusal arrives, not at T1: the master
  ends every activation wait on causes 44-47 (unknown type, cause, common address,
  object address) as well as on COT 7 and 10, and reports `ErrRefused` naming the
  cause.
- Counter interrogation honours the QCC freeze qualifier: FRZ 1 freezes, 2 freezes
  and resets, 3 resets, and a read (FRZ 0) reports the frozen snapshot until the
  next freeze or reset. A freeze or a reset is confirmed on its own — the master
  returns at the confirmation and does not wait for a termination frame.
- Parameters are held in memory per outstation; there is no persistence layer.
- File transfer is streamed segment by segment; `DownloadFile` verifies the section
  checksum when the outstation sends one. A step the far side refuses returns
  `ErrFileRefused` (which also matches `ErrFileTransfer`) at the refusal frame, not
  at the deadline — that includes the negative `F_SC_NA_1` g60870's own outstation
  sends when it cannot read the file.
- A section that delivers fewer octets than the far side announced is `ErrFileGap`,
  not a checksum mismatch: a lost frame is the symptom, and a full queue at the far
  side is the usual cause. The outstation queue defaults to 16384 frames, which
  holds a 2 MB file at the default 200-octet segment.
- The file types carry a numeric name (NOF), not a string: `FileEntry.NOF` is what a
  listing reports and what `FileProvider.Read`/`Write` receive. NOF 0 means "the file
  at that address", which is what a master that names no file sends.
