package iec

// Encoder appends into a caller-provided buffer. With enough capacity the
// encode path performs no allocation.
type Encoder struct {
	b []byte
}

// NewEncoder starts from buf, reusing its capacity.
func NewEncoder(buf []byte) *Encoder { return &Encoder{b: buf[:0]} }

// Bytes returns the encoded bytes.
func (e *Encoder) Bytes() []byte { return e.b }

// Len reports how many bytes were written.
func (e *Encoder) Len() int { return len(e.b) }

// U8 appends one octet.
func (e *Encoder) U8(v uint8) { e.b = append(e.b, v) }

// U16 appends a little-endian 16-bit value.
func (e *Encoder) U16(v uint16) { e.b = append(e.b, byte(v), byte(v>>8)) }

// U24 appends a little-endian 24-bit value.
func (e *Encoder) U24(v uint32) { e.b = append(e.b, byte(v), byte(v>>8), byte(v>>16)) }

// U32 appends a little-endian 32-bit value.
func (e *Encoder) U32(v uint32) {
	e.b = append(e.b, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
}

// Append appends raw bytes.
func (e *Encoder) Append(p []byte) { e.b = append(e.b, p...) }
