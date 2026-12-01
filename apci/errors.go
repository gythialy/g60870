package apci

import (
	"errors"
	"fmt"
)

// Sentinel errors reported by this package. Callers classify with errors.Is;
// protocol context comes from ProtocolError.
var (
	// ErrBadLength is returned for a length field outside 4..253 or an ASDU
	// that does not fit into one frame.
	ErrBadLength = errors.New("apci: bad length")
	// ErrShortFrame is returned when fewer bytes arrived than the frame
	// declares.
	ErrShortFrame = errors.New("apci: short frame")
	// ErrFormat is returned for an impossible combination of control octets.
	ErrFormat = errors.New("apci: malformed control field")
	// ErrSequence is returned for a sequence number outside the window.
	ErrSequence = errors.New("apci: sequence error")
	// ErrConfig is returned for options that cannot describe a session.
	ErrConfig = errors.New("apci: invalid options")
)

// Fault names used in ProtocolError.Detail classification.
const (
	faultBadLength  = "bad length"
	faultShortFrame = "short frame"
	faultFormat     = "malformed control field"
	faultSequence   = "sequence error"
)

// ProtocolError is a wire fault detected by the link layer. It carries no
// decoded application data: the link moves opaque bytes.
type ProtocolError struct {
	Fault  string // one of the fault constants above
	Detail string // what exactly was wrong, for logs and tests
}

// Error implements error.
func (e *ProtocolError) Error() string {
	return fmt.Sprintf("apci: %s: %s", e.Fault, e.Detail)
}

// Unwrap maps the fault to the sentinel callers can test with errors.Is.
func (e *ProtocolError) Unwrap() error {
	switch e.Fault {
	case faultBadLength:
		return ErrBadLength
	case faultShortFrame:
		return ErrShortFrame
	case faultFormat:
		return ErrFormat
	case faultSequence:
		return ErrSequence
	}
	return nil
}

// ConfigError names the option that makes a session impossible.
type ConfigError struct {
	Field  string
	Detail string
}

// Error implements error.
func (e *ConfigError) Error() string {
	return fmt.Sprintf("apci: option %s: %s", e.Field, e.Detail)
}

// Unwrap reports ErrConfig.
func (e *ConfigError) Unwrap() error { return ErrConfig }
