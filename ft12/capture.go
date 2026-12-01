package ft12

import "io"

// recReader remembers the octets of the frame currently being read, so the bus
// can record what the line carried even when the frame fails to decode. It is
// only used when a recorder is attached, so a bus without one reads its
// transport directly.
type recReader struct {
	r   io.Reader
	raw []byte
}

// Read passes the read through and appends the octets it returned.
func (t *recReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	t.raw = append(t.raw, p[:n]...)
	return n, err
}

// reset drops what the previous frame left behind.
func (t *recReader) reset() { t.raw = t.raw[:0] }

// recordAddr returns the link address an encoded frame carries at the given
// width, or zero for the single-character frame, which has no address field. It reads the octets rather
// than a Frame because the bus records on the octet path, where the address of a
// frame that failed to decode is still visible.
func recordAddr(data []byte, addrLen int) uint16 {
	wide := addrLen == 2
	switch {
	case len(data) > 3 && data[0] == StartOctet:
		// 10H C A... CS 16H
		return decodeAddr(data[2:], boolInt(wide))
	case len(data) > 6 && data[0] == StartVarOctet:
		// 68H L L 68H C A... <ASDU> CS 16H
		return decodeAddr(data[5:], boolInt(wide))
	default:
		return 0
	}
}

// boolInt turns the width flag of recordAddr into the octet count decodeAddr
// expects.
func boolInt(wide bool) int {
	if wide {
		return 2
	}
	return 1
}
