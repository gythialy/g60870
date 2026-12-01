package sdk

import "github.com/gythialy/g60870/iec"

// RegisterExtension installs a codec for a private or extension ASDU type
// (128-255). It is the SDK-level entry point to iec.Register; the registry is
// process-wide, so register before constructing a master or outstation.
func RegisterExtension(t iec.TypeID, c iec.Codec) error { return iec.Register(t, c) }

// RegisterRawExtension installs the opaque RawObject codec for an extension
// type: the payload is preserved byte for byte and the caller interprets it.
func RegisterRawExtension(t iec.TypeID) error { return iec.RegisterRaw(t) }
