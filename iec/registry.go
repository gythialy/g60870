package iec

import (
	"fmt"
	"sync"
)

// Codec encodes and decodes one extension type. Decode receives the decoder
// positioned at the first octet after the information object address.
type Codec struct {
	Decode func(d *Decoder, addr uint32, fl FieldLengths) (Object, error)
	Encode func(e *Encoder, o Object) error
}

var (
	registryMu sync.RWMutex
	registry   = map[TypeID]Codec{}
)

// Register installs a codec for a private or extension type (128-255).
// Standard types cannot be overridden: a library that lets a caller redefine
// M_SP_NA_1 produces undiagnosable interoperability failures.
func Register(t TypeID, c Codec) error {
	if t < 128 {
		return fmt.Errorf("%w: %s is a standard type", ErrReservedType, t)
	}
	if c.Decode == nil || c.Encode == nil {
		return fmt.Errorf("%w: codec for %s is incomplete", ErrUnknownType, t)
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, exists := registry[t]; exists {
		return fmt.Errorf("%w: %s already registered", ErrReservedType, t)
	}
	registry[t] = c
	return nil
}

// Unregister removes an extension codec. It exists for tests.
func Unregister(t TypeID) {
	registryMu.Lock()
	defer registryMu.Unlock()
	delete(registry, t)
}

func lookup(t TypeID) (Codec, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	c, ok := registry[t]
	return c, ok
}
