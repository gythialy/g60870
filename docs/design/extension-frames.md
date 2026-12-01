# Extension frames in the API and SDK

> Status: implemented in `iec` and `sdk`; this document is the contract.

## 1. What "extension frame" means

IEC 60870-5-101/-104 assigns type identifications 1–127 to standard ASDUs.
128–255 are private or vendor extensions. They travel on the same link, carry
the same header, and differ only in the information-element layout.

The library must satisfy two requirements at once:

1. **Preserve unknown frames.** A frame for a type the library does not model
   must round-trip byte for byte, so a monitor or gateway does not corrupt it.
2. **Let an application model its own type.** A vendor type should decode into
   a Go value the application can use, not into an opaque blob it has to parse
   again.

## 2. Three levels of support

| Level | API | Use when |
| --- | --- | --- |
| Opaque | `iec.RegisterRaw(t)` + `iec.RawObject` | You only forward or log the frame. The payload is preserved byte for byte. |
| Typed | `iec.Register(t, iec.Codec{Decode, Encode})` | You own the type and want a Go struct. |
| SDK | `sdk.RegisterExtension` / `sdk.RegisterRawExtension` | Same as above, reachable without importing `iec` directly. |

All three install into one process-wide registry. Registration is append-only
and refuses to redefine a standard type (`t < 128`) or an already registered
extension type. `iec.Unregister` exists for tests only.

## 3. The `Object` contract

An extension object implements the same interface as a built-in object:

```go
type Object interface {
    Addr() uint32
    IECObject()
}
```

`IECObject` is an exported marker. It keeps the interface closed to accidental
implementations, while allowing an extension package to opt in. The marker has
no behaviour; it exists so `[]Object` stays a sum type the codec can switch on.

## 4. Typed codec

```go
const vendorType iec.TypeID = 200

type vendorValue struct {
    IOA uint32
    Raw uint16
    Sta uint8
}

func (v *vendorValue) Addr() uint32 { return v.IOA }
func (*vendorValue) IECObject()     {}

iec.Register(vendorType, iec.Codec{
    Decode: func(d *iec.Decoder, addr uint32, _ iec.FieldLengths) (iec.Object, error) {
        return &vendorValue{IOA: addr, Raw: d.U16(), Sta: d.U8()}, d.Err()
    },
    Encode: func(e *iec.Encoder, o iec.Object) error {
        v := o.(*vendorValue)
        e.U16(v.Raw)
        e.U8(v.Sta)
        return nil
    },
})
```

Rules:

- `Decode` starts **after** the information object address; the registry reads
  the address and passes it in.
- `Encode` writes only the information element; the registry writes the address.
- Return `d.Err()` (or check it) so a truncated payload fails once, at the end.
- A codec is called per object. A type with a variable-length element must
  consume exactly its own octets; the decoder is not re-synchronised afterwards.

## 5. Opaque codec

```go
iec.RegisterRaw(201)

a := &iec.ASDU{
    Type: 201,
    Cause: iec.Cause{Reason: iec.COTSpontaneous},
    CA: 1,
    Objects: []iec.Object{
        &iec.RawObject{IOA: 7, Data: []byte{0xde, 0xad, 0xbe, 0xef}},
    },
}
```

`RawObject` consumes every octet after its address, so an opaque extension ASDU
carries exactly one object. A type with several objects needs a typed codec that
knows the element length.

## 6. SDK surface

```go
sdk.RegisterExtension(t, codec) // forwards to iec.Register
sdk.RegisterRawExtension(t)    // forwards to iec.RegisterRaw
```

The registry is process-wide, so register before `sdk.NewMaster` or
`sdk.NewOutstation`. The SDK adds no second registry and no per-connection
override: two connections that need different layouts for the same type must be
separate processes, or use different type identifications.

## 7. Interaction with profiles

Extension frames use the same `FieldLengths` as standard frames. The codec gets
`fl` and may use it, but most vendor types have a fixed element layout and
ignore it. The header (COT/CA/IOA widths) is handled by the registry, not by the
codec.

## 8. Failure modes

| Condition | Result |
| --- | --- |
| `t < 128` | `ErrReservedType` |
| codec missing Decode or Encode | `ErrUnknownType` |
| type already registered | `ErrReservedType` |
| decoder truncated | `ErrShortFrame` |
| typed codec gets the wrong Go type | `ErrUnknownType` |
| unknown type with no codec | `RawObject` is not invented; `Decode` returns `ErrUnknownType` |

## 9. Tests and example

- `iec/extension_test.go`: raw round trip, standard-type rejection, wrong-object rejection.
- `examples/extension-frame`: a complete typed codec, runnable with
  `go run ./examples/extension-frame`.
- `e2e/interop_test.go`: every standard frame through the third-party codec and
  through real 104/101 links. Extension frames are not in the standard vector
  set; the example is their end-to-end check.
