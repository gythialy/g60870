// Package tcp carries IEC 60870-5-101 over a TCP connection instead of a
// serial port, which is how a gateway exposes an FT1.2 line to a station that
// has no serial hardware.
//
// The transport moves octets and nothing else: framing, link addresses, the
// inter-frame gap and the polling procedures stay in ft12. Because TCP is a
// stream rather than a wire, it cannot reproduce the timing of a line; it can
// only deliver the same bytes, in order, in both directions.
package tcp
