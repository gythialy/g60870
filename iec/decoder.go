package iec

// Decoder is a zero-copy cursor with a sticky error. Field accessors return the
// zero value after the first failure, so callers check Err once at the end.
type Decoder struct {
	b   []byte
	i   int
	err error
}

// NewDecoder wraps b. The slice is not copied and must outlive the decode.
func NewDecoder(b []byte) *Decoder { return &Decoder{b: b} }

// Err returns the first error encountered.
func (d *Decoder) Err() error { return d.err }

// Remaining reports unread bytes.
func (d *Decoder) Remaining() int {
	if d.i >= len(d.b) {
		return 0
	}
	return len(d.b) - d.i
}

func (d *Decoder) fail(err error) {
	if d.err == nil {
		d.err = err
	}
}

// U8 reads one octet.
func (d *Decoder) U8() uint8 {
	if d.err != nil {
		return 0
	}
	if d.i >= len(d.b) {
		d.fail(ErrShortFrame)
		return 0
	}
	v := d.b[d.i]
	d.i++
	return v
}

// U16 reads a little-endian 16-bit value.
func (d *Decoder) U16() uint16 {
	lo := d.U8()
	hi := d.U8()
	return uint16(lo) | uint16(hi)<<8
}

// U24 reads a little-endian 24-bit value.
func (d *Decoder) U24() uint32 {
	lo := d.U8()
	mid := d.U8()
	hi := d.U8()
	return uint32(lo) | uint32(mid)<<8 | uint32(hi)<<16
}

// Bytes reads n bytes without copying.
func (d *Decoder) Bytes(n int) []byte {
	if d.err != nil {
		return nil
	}
	if n < 0 || d.i+n > len(d.b) {
		d.fail(ErrShortFrame)
		return nil
	}
	v := d.b[d.i : d.i+n]
	d.i += n
	return v
}

// Skip advances n bytes.
func (d *Decoder) Skip(n int) { _ = d.Bytes(n) }

// U32 reads a little-endian 32-bit value.
func (d *Decoder) U32() uint32 {
	lo := d.U16()
	hi := d.U16()
	return uint32(lo) | uint32(hi)<<16
}
