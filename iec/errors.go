package iec

import (
	"errors"
	"fmt"
)

// Sentinel errors. Callers classify with errors.Is; context comes from
// ProtocolError.
var (
	ErrShortFrame   = errors.New("iec: frame too short")
	ErrBadLength    = errors.New("iec: inconsistent length")
	ErrUnknownType  = errors.New("iec: unknown type id")
	ErrFieldLength  = errors.New("iec: invalid field length")
	ErrSequenceAddr = errors.New("iec: sequence addresses not consecutive")
	ErrNotPermitted = errors.New("iec: cause not permitted")
	ErrTooMany      = errors.New("iec: too many information objects")
	ErrReservedType = errors.New("iec: type id is reserved")
)

// ProtocolError carries the layer and the offending type identifier.
type ProtocolError struct {
	Layer  string
	Fault  string
	Type   TypeID
	Detail string
}

func (e *ProtocolError) Error() string {
	if e.Type != 0 {
		return fmt.Sprintf("iec: %s: %s (type %d: %s)", e.Layer, e.Fault, e.Type, e.Detail)
	}
	return fmt.Sprintf("iec: %s: %s: %s", e.Layer, e.Fault, e.Detail)
}

func (e *ProtocolError) Unwrap() error {
	switch e.Fault {
	case "short frame":
		return ErrShortFrame
	case "bad length":
		return ErrBadLength
	case "unknown type":
		return ErrUnknownType
	}
	return nil
}
