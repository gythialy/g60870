package ft12

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
	"github.com/gythialy/g60870/transport/serial"
)

// TestFrameRoundTripAtEachWidth pins the octets a frame puts on the wire at one
// and two link address octets: L counts the address, and the checksum sums every
// address octet.
func TestFrameRoundTripAtEachWidth(t *testing.T) {
	tests := []struct {
		name string
		f    Frame
		want []byte
	}{
		{
			name: "fixed, one octet",
			f:    Frame{Kind: KindFixed, Ctrl: Ctrl(0x40), Addr: 1},
			// CS = 0x40 + 0x01
			want: []byte{0x10, 0x40, 0x01, 0x41, 0x16},
		},
		{
			name: "fixed, two octets",
			f:    Frame{Kind: KindFixed, Ctrl: Ctrl(0x40), Addr: 0x1234, AddrLen: 2},
			// CS = 0x40 + 0x12 + 0x34
			want: []byte{0x10, 0x40, 0x12, 0x34, 0x86, 0x16},
		},
		{
			name: "variable, one octet",
			f:    Frame{Kind: KindVariable, Ctrl: Ctrl(0x53), Addr: 1, ASDU: []byte{0x01, 0x02}},
			// L = 2 octets of ASDU + control + address + checksum = 5
			want: []byte{0x68, 0x05, 0x05, 0x68, 0x53, 0x01, 0x01, 0x02, 0x57, 0x16},
		},
		{
			name: "variable, two octets",
			f:    Frame{Kind: KindVariable, Ctrl: Ctrl(0x53), Addr: 0x1234, AddrLen: 2, ASDU: []byte{0x01, 0x02}},
			// L = 2 octets of ASDU + control + two address octets + checksum = 6
			want: []byte{0x68, 0x06, 0x06, 0x68, 0x53, 0x12, 0x34, 0x01, 0x02, 0x9C, 0x16},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.f.Encode()
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("wire = % X, want % X", got, tc.want)
			}
			width := max(tc.f.AddrLen, 1)
			back, err := ReadFrameWidth(bytes.NewReader(got), width)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if back.Addr != tc.f.Addr || back.Ctrl != tc.f.Ctrl || !bytes.Equal(back.ASDU, tc.f.ASDU) {
				t.Fatalf("decoded %+v, want %+v", back, tc.f)
			}
		})
	}
}

// TestReadFrameWidthRejectsAShortLength asserts a length octet that cannot hold
// the configured address is refused by name.
func TestReadFrameWidthRejectsAShortLength(t *testing.T) {
	// L=4 is a valid one-octet frame with a one-octet ASDU, but too short for a
	// two-octet address, which needs L>=5.
	raw := []byte{0x68, 0x04, 0x04, 0x68, 0x53, 0x01, 0x01, 0x55, 0x16}
	if _, err := ReadFrameWidth(bytes.NewReader(raw), 2); !errors.Is(err, ErrBadLength) {
		t.Fatalf("err = %v, want ErrBadLength", err)
	}
	if _, err := ReadFrameWidth(bytes.NewReader(raw), 3); !errors.Is(err, ErrAddrWidth) {
		t.Fatalf("err = %v, want ErrAddrWidth", err)
	}
}

// TestOptionsFromProfileCarriesTheWidth asserts the profile's link address width
// reaches the bus, which is the plumbing that was missing: the preset named a
// width the codec never saw.
func TestOptionsFromProfileCarriesTheWidth(t *testing.T) {
	if got := profile.IEC101.LinkAddrLen; got != 1 {
		t.Fatalf("IEC101 LinkAddrLen = %d, want the standard's one octet", got)
	}
	if got := OptionsFromProfile(profile.IEC101).normalize().AddrLen; got != 1 {
		t.Fatalf("bus AddrLen = %d, want 1", got)
	}
	wide := profile.IEC101.With(func(p *profile.Profile) { p.LinkAddrLen = 2 })
	if got := OptionsFromProfile(wide).normalize().AddrLen; got != 2 {
		t.Fatalf("bus AddrLen = %d, want 2", got)
	}
	bus := NewBus(&nopReadWriter{}, OptionsFromProfile(wide))
	defer func() { _ = bus.Close() }()
	if got := bus.AddrLen(); got != 2 {
		t.Fatalf("Bus.AddrLen = %d, want 2", got)
	}
}

// TestUnbalancedSessionAtTwoOctetAddress runs a real reset and a data exchange
// with a wide link address, which is the case the codec could not express.
func TestUnbalancedSessionAtTwoOctetAddress(t *testing.T) {
	pair := serial.Sim()
	defer func() { _ = pair.Close() }()

	opts := testOptions()
	opts.AddrLen = 2
	const addr uint16 = 0x1234
	pbus, sbus := NewBus(pair.A, opts), NewBus(pair.B, opts)
	prim, err := NewPrimary(pbus, addr)
	if err != nil {
		t.Fatalf("primary: %v", err)
	}
	sec, err := NewSecondary(sbus, addr)
	if err != nil {
		t.Fatalf("secondary: %v", err)
	}
	defer func() { _ = prim.Close() }()
	defer func() { _ = sec.Close() }()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := prim.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	if got := prim.State(); got != link.StateTransfer {
		t.Fatalf("primary state = %v, want transfer", got)
	}

	payload := []byte{0x2D, 0x01, 0x06}
	if err := prim.Send(ctx, payload, link.SendOptions{Class: link.Class2}); err != nil {
		t.Fatalf("send: %v", err)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-sec.Recv():
			if ev.Kind != link.EventData {
				continue // the link comes up before the data does
			}
			if !bytes.Equal(ev.PDU, payload) {
				t.Fatalf("secondary received % X, want % X", ev.PDU, payload)
			}
			return
		case <-deadline:
			t.Fatal("no data reached the secondary")
		}
	}
}

// TestStationAddressMustFitTheWidth asserts a two-octet station address is
// refused on a one-octet line and accepted on a wide one.
func TestStationAddressMustFitTheWidth(t *testing.T) {
	narrow := NewBus(&nopReadWriter{}, Options{Baud: 9600, AddrLen: 1})
	defer func() { _ = narrow.Close() }()
	if _, err := NewPrimary(narrow, 0x1234); !errors.Is(err, ErrAddrOutOfRange) {
		t.Fatalf("err = %v, want ErrAddrOutOfRange", err)
	}
	wide := NewBus(&nopReadWriter{}, Options{Baud: 9600, AddrLen: 2})
	defer func() { _ = wide.Close() }()
	if _, err := NewPrimary(wide, 0x1234); err != nil {
		t.Fatalf("wide address refused: %v", err)
	}
	if _, err := NewPrimary(wide, BroadcastAddr(2)); !errors.Is(err, ErrAddrOutOfRange) {
		t.Fatalf("broadcast accepted as a station address: %v", err)
	}
}

// nopReadWriter is a line nobody writes to: enough to build a bus in the tests
// that only check its options.
type nopReadWriter struct{}

func (nopReadWriter) Read([]byte) (int, error) { select {} }

func (nopReadWriter) Write(p []byte) (int, error) { return len(p), nil }
