# go60870

> **⚠️ Experimental — work in progress.**
> This repository is at the design stage. There is no usable code yet, the API will
> change without notice, and nothing here should be deployed to a production SCADA
> system.

A pure-Go implementation of the IEC 60870-5-101 and IEC 60870-5-104 telecontrol
protocols, aimed at both controlling stations (master) and controlled stations
(outstation).

The implementation follows the standards and the Chinese grid profiles
(DL/T 634.5101-2002, DL/T 634.5104-2002 and the CSG implementation guidelines).
It is not derived from any existing implementation.

## Status

| Phase | Content | State |
| ----- | ------- | ----- |
| P0 | Repository skeleton, CI, core types | not started |
| P1 | Application layer (`iec`): ASDU, information elements, fuzzing | not started |
| P2 | IEC 104 link (`apci`) + station layer, end to end | not started |
| P3 | IEC 101 link (`ft12`), serial and serial-gateway transports | not started |
| P4 | Balanced mode, dual-network redundancy, reconnect supervisor | not started |
| P5 | CLI tools and documentation | not started |

## Intended shape

```go
// IEC 104 master (target API, not implemented yet)
conn, err := apci.Dial(ctx, "10.1.1.10:2404", apci.Options{Profile: profile.DL5104})
if err != nil {
    return err
}
m := station.NewMaster(conn, station.Options{Profile: profile.DL5104})
if err := m.Start(ctx); err != nil { // STARTDT -> interrogation -> clock sync
    return err
}
```

```go
// IEC 101 outstation over serial (target API, not implemented yet)
bus, err := ft12.Open(port, ft12.Options{Baud: 9600, Parity: ft12.Even, Mode: profile.Unbalanced})
o := station.NewOutstation(bus.Addr(1), station.Options{Profile: profile.DL5101})
o.SetPoint(0x0001, iec.SinglePoint{Val: true})
```

## Scope

- IEC 60870-5-101: FT1.2 framing (single character, fixed and variable frames),
  balanced and unbalanced transmission selected by configuration, FCB/FCV handling,
  class 1 / class 2 data, multi-drop bus polling.
- IEC 60870-5-104: APCI (I/S/U frames), 15-bit sequence numbers, k/w windows,
  t0–t3 timers, STARTDT/STOPDT/TESTFR, TLS.
- Shared application layer: type IDs 1–127, private/extension types 128–255 with a
  registration hook, CP16/CP24/CP56Time2a.
- Station layer: point store, interrogation, change detection and SOE, telecontrol
  state machine, clock synchronisation, priority queues, dual-network redundancy.
- Out of scope: IEC 60870-5-102, IEC 60870-5-103, IEC 61850, IEC 62351.

## Documentation

- [Feature breakdown](docs/product/feature-breakdown.md) — atomic features, acceptance
  criteria, code handoff and test plan.

## License

MIT. See [LICENSE](LICENSE).
