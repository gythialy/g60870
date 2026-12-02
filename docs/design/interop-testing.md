# Interoperability testing

## Peer

`e2e/interop_test.go` uses `github.com/otfabric/go-iec60870-5` (MIT) as the
independent implementation. It is a test-only dependency: the library itself
still has no runtime dependency outside the standard library.

The peer was chosen because it implements the same three layers independently:
`asdu` (application), `iec104/apci` (104 framing) and `ft12` (101 framing), and
it publishes its own interop evidence against lib60870-C, j60870 and others.

## What is compared

| Test | Coverage |
| --- | --- |
| `TestASDUInteropAllStandardFrames` | Every standard type in `e2e/testdata/frames.txt`: the peer decodes the frame, then re-encodes it; the octets must match. |
| `TestAPCIInteropWithThirdParty` | I, S and all six U functions, octet for octet. |
| `TestFT12InteropWithThirdParty` | Single-character, fixed and variable FT 1.2 frames. |
| `Test104AllFramesEndToEnd` | Every standard ASDU through a real 104 session; the peer receives the same octets. |
| `TestInterop*` (`interop_contract_test.go`) | The frame layout and handshake a peer built elsewhere expects, with literal octets: a controlled station never sends STARTDT act; the types whose information object carries no address are read and written without one, in both the value-only form lib60870 uses and the address-bearing form go-iecp5 writes; `C_RD_NA_1` keeps its address. |
| `Test101AllFramesEndToEnd` | Every standard ASDU through the PTY FT 1.2 line; the peer receives the same octets. |

The frame list is generated from the same literals as `iec/vectors_test.go`.
`iec` owns the normative vectors; `e2e/testdata/frames.txt` is the shared copy
so the link tests can replay them without importing test-only symbols.

## The peers disagree about the system address

A system information object is the element alone — `C_IC_NA_1` is a QOI,
`M_EI_NA_1` is a COI — and IEC 60870-5-101 defines no information object address
for it. lib60870 follows that; go-iecp5 (and the reference Go codec used by
`interop_test.go`) writes an address for every type and its decoder rejects a
frame without one. The parameter types 110-113 are not affected: their address
is part of the object in every implementation.

So decoding accepts both forms, and encoding picks one: the standard form by
default, the address-bearing form through `iec.EncodeOptions{SystemIOA: true}`.
`e2e/interop_thirdparty_test.go` drives a go-iecp5 client and server with that
option; `e2e/interop_contract_test.go` pins the standard form with literal
octets (#85).

## Known divergences

These are recorded, not hidden:

1. **FT 1.2 variable-length field.** The peer computes `L = C + A + data` and
   omits the checksum octet. IEC 60870-5-1 defines `L` as every octet after the
   length field, including the checksum, so this library emits `L` one greater.
   The test asserts the difference explicitly and logs it.
2. **`C_SC_TA_1` QU bits.** The peer canonicalises the qualifier bits of a
   select command (our vector uses the reserved `QU=2` short-pulse value). The
   header and address match; the test logs the one-octet difference.
3. **File transfer types 120–127.** The peer has no model for them; the test
   skips them and the local wire-vector + link tests cover them.
4. **Addrless system types.** The peer writes an information object address for
   every type. IEC 60870-5-101 defines none for `M_EI_NA_1`, `C_IC_NA_1`,
   `C_CI_NA_1`, `C_CS_NA_1`, `C_TS_NA_1`, `C_RP_NA_1`, `C_CD_NA_1` and
   `C_TS_TA_1`, so the test skips them; `iec` covers both the standard and the
   address-bearing form (`TestAddrlessVectorsAcceptAddressBearingForm`).
   `C_RD_NA_1` and the parameter types 110-113 keep their address: it names the
   object (issue #89).

## Running

```bash
go test ./e2e -v
```

The third-party module is pinned in `go.mod`; update it deliberately and rerun
the suite. A new divergence is a finding: decide whether this library or the
peer is wrong before changing the test.
