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

// errNoCodec says a family encoder or decoder has no case for the type. It is
// internal glue between the codec files and the dispatch in asdu.go and never
// reaches a caller.
var errNoCodec = errors.New("iec: no codec case")

// typeMismatch reports an element of the wrong Go type for the wire type.
func typeMismatch(t TypeID, o Object) error {
	return fmt.Errorf("%w: type %s cannot carry %T", ErrUnknownType, t, o)
}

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

// Is reports whether e matches target, so errors.Is works through wrapping.
func (e *ProtocolError) Is(target error) bool {
	if target == nil {
		return e == nil
	}
	if pe, ok := target.(*ProtocolError); ok {
		if e.Fault != pe.Fault {
			return false
		}
		if pe.Layer != "" && e.Layer != pe.Layer {
			return false
		}
		if pe.Type != 0 && e.Type != pe.Type {
			return false
		}
		if pe.Detail != "" && e.Detail != pe.Detail {
			return false
		}
		return true
	}
	return errors.Is(e.Unwrap(), target)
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
