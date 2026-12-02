// Contract checks for the parts of the wire only a peer built elsewhere can
// catch: the STARTDT handshake and the frame layout of a system ASDU.
//
// Every frame is literal on purpose. An expectation built with our own encoder
// agrees with whatever that encoder does, which is how #84 and #85 stayed
// invisible: the reference codec in interop_test.go writes an information object
// address for every type too.
//
// Layout: lib60870 (cs101_asdu.c, getInformationObjectSize) answers 1 octet for
// C_IC_NA_1 and M_EI_NA_1, 0 for C_RD_NA_1 and 7 for C_CS_NA_1, and writes no
// information object address in front of them. C_RD_NA_1 is the exception: it
// carries no element, and its address names the object to read.
package e2e

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gythialy/g60870/apci"
	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
	"github.com/gythialy/g60870/station"
)

const (
	startDTAct = "68 04 07 00 00 00"
	startDTCon = "68 04 0b 00 00 00"
	// cicActivation is C_IC_NA_1 COT activation, CA 1, QOI 20, no address.
	cicActivation = "68 0b 00 00 00 00 64 01 06 00 01 00 14"
)

// valueOnlyASDUs is one frame per type whose information object is the element
// alone, in the layout both peer stacks send: COT 2 (cause and originator), CA 2,
// IOA 3, CA 1.
//
// The P_ME_* bodies carry the value first and the qualifier last (§7.3.5), which
// is what lib60870 and go-iecp5 both write (issue #90).
var valueOnlyASDUs = []struct {
	name string
	typ  iec.TypeID
	hex  string
}{
	{"M_EI_NA_1", iec.MEINA1, "46 01 04 00 01 00 00"},
	{"C_IC_NA_1", iec.CICNA1, "64 01 06 00 01 00 14"},
	{"C_CI_NA_1", iec.CCINA1, "65 01 06 00 01 00 05"},
	{"C_CS_NA_1", iec.CCSNA1, "67 01 06 00 01 00 8c 3c 1e 09 9e 07 1a"},
	{"C_TS_NA_1", iec.CTSNA1, "68 01 06 00 01 00 aa 55"},
	{"C_RP_NA_1", iec.CRPNA1, "69 01 06 00 01 00 01"},
	{"C_CD_NA_1", iec.CCDNA1, "6a 01 06 00 01 00 f4 01"},
	{"C_TS_TA_1", iec.CTSTA1, "6b 01 06 00 01 00 07 00 8c 3c 1e 09 9e 07 1a"},
	{"P_ME_NA_1", iec.PMENA1, "6e 01 06 00 01 00 18 fc 01"},
	{"P_ME_NB_1", iec.PMENB1, "6f 01 06 00 01 00 2b 02 02"},
	{"P_ME_NC_1", iec.PMENC1, "70 01 06 00 01 00 00 00 48 41 03"},
	{"P_AC_NA_1", iec.PACNA1, "71 01 06 00 01 00 02"},
}

func mustFrame(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatalf("frame %q: %v", s, err)
	}
	return b
}

// readFrame reads one APCI frame; it returns the deadline error as-is so a
// caller can treat silence as an outcome.
func readFrame(c net.Conn, d time.Duration) ([]byte, error) {
	if err := c.SetReadDeadline(time.Now().Add(d)); err != nil {
		return nil, err
	}
	head := make([]byte, 2)
	if _, err := io.ReadFull(c, head); err != nil {
		return nil, err
	}
	if head[0] != 0x68 {
		return nil, fmt.Errorf("a frame starts with 0x%02x, not 0x68", head[0])
	}
	rest := make([]byte, int(head[1]))
	if _, err := io.ReadFull(c, rest); err != nil {
		return nil, err
	}
	return append(head, rest...), nil
}

// readFor collects every frame that arrives inside d. Silence, a closed
// connection and a broken one all end the window.
func readFor(c net.Conn, d time.Duration) [][]byte {
	var out [][]byte
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		f, err := readFrame(c, time.Until(deadline))
		if err != nil {
			break
		}
		out = append(out, f)
	}
	return out
}

// iFrame reports whether f carries an ASDU and returns it.
func iFrame(f []byte) ([]byte, bool) {
	if len(f) < 6 || f[2]&0x01 != 0 {
		return nil, false
	}
	return f[6:], true
}

func isU(f []byte, control byte) bool {
	return len(f) == 6 && f[2] == control
}

// headerLen is the ASDU header width of the 104 profile: type, VSQ, COT, OA and
// a two-octet CA. The element follows it, and the information object address
// belongs between the two.
func headerLen() int { return 2 + 2 + 2 }

// writeI sends one I frame carrying asdu, advancing N(S) the way a master does.
// A repeated sequence number is a resync, which the link may drop.
func writeI(t *testing.T, c net.Conn, ns uint16, asdu []byte) {
	t.Helper()
	pdu := []byte{0x68, byte(len(asdu) + 4), byte(ns << 1), byte(ns >> 7), 0, 0}
	pdu = append(pdu, asdu...)
	if _, err := c.Write(pdu); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// interopOutstation starts a controlled station on loopback and returns a raw
// connection to it. The peer is a socket and a pile of literal frames, not a
// g60870 master, so nothing in the station layer can hide a framing difference.
func interopOutstation(ctx context.Context, t *testing.T) net.Conn {
	t.Helper()
	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		go serve104(ctx, c)
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return dialRaw(t, ln)
}

// dialRaw connects to a listener with a plain socket.
func dialRaw(t *testing.T, ln *apci.Listener) net.Conn {
	t.Helper()
	raw, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return raw
}

// startTransfer writes STARTDT act and consumes the con.
func startTransfer(t *testing.T, raw net.Conn) {
	t.Helper()
	if _, err := raw.Write(mustFrame(t, startDTAct)); err != nil {
		t.Fatalf("write startdt: %v", err)
	}
	f, err := readFrame(raw, 2*time.Second)
	if err != nil {
		t.Fatalf("no STARTDT con: %v", err)
	}
	if !isU(f, 0x0b) {
		t.Fatalf("answered act with % x, want a STARTDT con", f)
	}
}

// asduLog records what a station decoded.
type asduLog struct {
	ch chan *iec.ASDU
}

func (l *asduLog) add(a *iec.ASDU) {
	select {
	case l.ch <- a:
	default:
	}
}

// next waits for the next decoded ASDU.
func (l *asduLog) next(t *testing.T, d time.Duration) *iec.ASDU {
	t.Helper()
	select {
	case a := <-l.ch:
		return a
	case <-time.After(d):
		t.Fatal("no ASDU was decoded")
		return nil
	}
}

// nextOf waits for the next decoded ASDU of type want, dropping the rest.
func (l *asduLog) nextOf(t *testing.T, want iec.TypeID, d time.Duration) *iec.ASDU {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		select {
		case a := <-l.ch:
			if a.Type == want {
				return a
			}
		case <-time.After(time.Until(deadline)):
		}
	}
	t.Fatalf("no %s was decoded", want)
	return nil
}

// observedOutstation starts a controlled station that records every ASDU it
// decodes, and returns a raw connection to it.
func observedOutstation(ctx context.Context, t *testing.T) (net.Conn, *asduLog) {
	t.Helper()
	addr, log := observedOutstationAt(ctx, t, iec.EncodeOptions{})
	raw, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return raw, log
}

// observedOutstationAt is observedOutstation without the dial: the third-party
// tests hand the address to a stack that opens its own connection.
func observedOutstationAt(ctx context.Context, t *testing.T, encode iec.EncodeOptions) (string, *asduLog) {
	t.Helper()
	log := &asduLog{ch: make(chan *iec.ASDU, 64)}
	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		go func() {
			defer func() { _ = c.Close() }()
			o, err := station.NewOutstation(c, station.OutstationOptions{
				CA:     1,
				Fields: profile.DL5104.Fields(),
				Encode: encode,
				OnASDU: log.add,
			})
			if err != nil {
				return
			}
			_ = o.Store().Add(station.Point{IOA: 1, Kind: station.KindSingle,
				Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1})
			_ = o.Store().Add(station.Point{IOA: 7, Kind: station.KindSingle,
				Value: &iec.SinglePoint{IOA: 7, Val: true}, Group: 1})
			if err := o.Start(ctx); err != nil {
				return
			}
			<-ctx.Done()
			_ = o.Close()
		}()
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String(), log
}

// Interop: a controlled station answers STARTDT, it never starts it. Sending
// act turns it into a second initiator and a conforming master ignores the
// frame, so the session never reaches data transfer (#84).
func TestInteropOutstationLeavesStartDTToTheMaster(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	raw := interopOutstation(ctx, t)
	for _, f := range readFor(raw, 300*time.Millisecond) {
		if isU(f, 0x07) {
			t.Fatalf("the outstation opened data transfer itself: % x", f)
		}
	}

	startTransfer(t, raw)

	// Once the master starts the link, the end of initialisation follows.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f, err := readFrame(raw, time.Until(deadline))
		if err != nil {
			break
		}
		if asdu, ok := iFrame(f); ok && len(asdu) > 0 && asdu[0] == 0x46 {
			return // M_EI_NA_1
		}
	}
	t.Fatal("no M_EI_NA_1 after the master started the link")
}

// Interop: a station interrogation with a value-only information object must be
// answered. lib60870 sends and expects `64 01 06 00 01 00 14` for C_IC_NA_1 and
// `64 01 0a 00 01 00 14` for its termination (#85).
func TestInteropOutstationAnswersValueOnlyInterrogation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	raw := interopOutstation(ctx, t)
	startTransfer(t, raw)

	if _, err := raw.Write(mustFrame(t, cicActivation)); err != nil {
		t.Fatalf("write interrogation: %v", err)
	}

	var actcon, data, actterm bool
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !actterm {
		f, err := readFrame(raw, time.Until(deadline))
		if err != nil {
			break
		}
		asdu, ok := iFrame(f)
		if !ok || len(asdu) < 6 {
			continue
		}
		cause := int(asdu[2]) | int(asdu[3])<<8
		switch {
		case asdu[0] == 0x64 && cause&0x3f == 7:
			actcon = true
		case asdu[0] == 0x64 && cause&0x3f == 10:
			actterm = true
		case asdu[0] != 0x64:
			data = true
		}
	}
	if !actcon || !data || !actterm {
		t.Fatalf("answer to a value-only interrogation: actcon=%v data=%v actterm=%v", actcon, data, actterm)
	}
}

// Interop: every type whose information object is the element alone decodes from
// the value-only frame. The address is where the extra three octets used to go,
// so a regression drops the frame instead of answering it.
func TestInteropOutstationDecodesEveryAddrlessASDU(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	raw, log := observedOutstation(ctx, t)
	startTransfer(t, raw)

	var ns uint16
	for _, tc := range valueOnlyASDUs {
		t.Run(tc.name, func(t *testing.T) {
			writeI(t, raw, ns, mustFrame(t, tc.hex))
			ns++
			got := log.next(t, 2*time.Second)
			if got.Type != tc.typ {
				t.Fatalf("decoded %s, want %s", got.Type, tc.typ)
			}
			if len(got.Objects) != 1 {
				t.Fatalf("%d objects, want 1", len(got.Objects))
			}
			if ioa := got.Objects[0].Addr(); ioa != 0 {
				t.Fatalf("address %d, want 0: the element carries none", ioa)
			}
		})
	}
}

// Interop: the address-bearing form stays accepted. go-iecp5 writes IOA 0 in
// front of every element, and a decoder that cannot read it keeps failing
// against go-iecp5-based systems the way #85 kept failing against lib60870.
func TestInteropOutstationDecodesAddressBearingSystemASDUs(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	raw, log := observedOutstation(ctx, t)
	startTransfer(t, raw)

	var ns uint16
	for _, tc := range valueOnlyASDUs {
		t.Run(tc.name, func(t *testing.T) {
			body := mustFrame(t, tc.hex)
			head := headerLen()
			asdu := append(append(append([]byte{}, body[:head]...), 0, 0, 0), body[head:]...)
			writeI(t, raw, ns, asdu)
			ns++
			if got := log.next(t, 2*time.Second); got.Type != tc.typ {
				t.Fatalf("decoded %s, want %s", got.Type, tc.typ)
			}
		})
	}
}

// Interop: C_RD_NA_1 has no element, but its address names the object to read,
// so it must survive a round trip with the address intact.
func TestInteropOutstationReadCommandKeepsItsAddress(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	raw, log := observedOutstation(ctx, t)
	startTransfer(t, raw)

	writeI(t, raw, 0, mustFrame(t, "66 01 05 00 01 00 07 00 00"))
	got := log.next(t, 2*time.Second)
	read, ok := got.Objects[0].(*iec.Read)
	if !ok || got.Type != iec.CRDNA1 {
		t.Fatalf("decoded %s %T, want C_RD_NA_1", got.Type, got.Objects[0])
	}
	if read.IOA != 7 {
		t.Fatalf("address %d, want 7", read.IOA)
	}
}

// Interop: the master sends the interrogating command in the same value-only
// form, so a lib60870 outstation matches it. This is the half that pinned the
// address in the first place.
func TestInteropMasterSendsValueOnlyInterrogation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	sent := make(chan []byte, 4)
	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		defer func() { _ = c.Close() }()
		for ev := range c.Recv() {
			if ev.Kind != link.EventData || len(ev.PDU) == 0 || ev.PDU[0] != byte(iec.CICNA1) {
				continue
			}
			select {
			case sent <- ev.PDU:
			default:
			}
			// Answer like a lib60870 outstation: actcon, one point, actterm.
			for _, asdu := range [][]byte{
				mustFrame(t, "64 01 07 00 01 00 14"),
				mustFrame(t, "01 01 14 00 01 00 01 00 00 01"),
				mustFrame(t, "64 01 0a 00 01 00 14"),
			} {
				if err := c.Send(ctx, asdu, link.SendOptions{}); err != nil {
					return
				}
			}
		}
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	conn, err := apci.Dial(ctx, ln.Addr().String(), apci.Options{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	m, err := station.NewMaster(conn, station.MasterOptions{
		CA:       1,
		Fields:   profile.DL5104.Fields(),
		Protocol: station.Proto104,
		InitSteps: []station.InitStep{
			station.StepStartDT,
			station.StepInterrogation,
		},
	})
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	defer func() { _ = m.Close() }()

	if err := m.Start(ctx); err != nil {
		t.Fatalf("interrogation: %v", err)
	}

	select {
	case pdu := <-sent:
		want := mustFrame(t, "64 01 06 00 01 00 14")
		if !bytes.Equal(pdu, want) {
			t.Fatalf("interrogating command is\n % x\nwant % x", pdu, want)
		}
	case <-ctx.Done():
		t.Fatal("the master sent no interrogation")
	}
}

// Interop: the master must complete an interrogation whose termination carries
// the value only. This is the half of #85 that keeps a user from connecting to
// a lib60870-based station at all.
func TestInteropMasterAcceptsValueOnlyActTerm(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	actcon := mustFrame(t, "64 01 07 00 01 00 14")
	single := mustFrame(t, "01 01 14 00 01 00 01 00 00 01") // M_SP_NA_1, IOA 1, on
	actterm := mustFrame(t, "64 01 0a 00 01 00 14")

	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		defer func() { _ = c.Close() }()
		for ev := range c.Recv() {
			if ev.Kind != link.EventData || len(ev.PDU) < 1 || ev.PDU[0] != 0x64 {
				continue
			}
			for _, asdu := range [][]byte{actcon, single, actterm} {
				if err := c.Send(ctx, asdu, link.SendOptions{}); err != nil {
					return
				}
			}
		}
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	conn, err := apci.Dial(ctx, ln.Addr().String(), apci.Options{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	m, err := station.NewMaster(conn, station.MasterOptions{
		CA:       1,
		Fields:   profile.DL5104.Fields(),
		Protocol: station.Proto104,
		InitSteps: []station.InitStep{
			station.StepStartDT,
			station.StepInterrogation,
		},
	})
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	defer func() { _ = m.Close() }()

	if err := m.Start(ctx); err != nil {
		t.Fatalf("the master dropped a value-only answer: %v", err)
	}
}
