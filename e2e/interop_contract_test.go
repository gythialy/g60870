//go:build interop

// The two contract checks only a peer built elsewhere can make. They are behind
// the `interop` build tag because they fail on main: each states what a
// conforming peer expects, and main does not do it yet.
//
//	go test -tags interop ./e2e -run Interop
//
// The frames below are the layout lib60870 uses — its
// getInformationObjectSize() answers 1 octet for C_IC_NA_1 and M_EI_NA_1,
// 0 for C_RD_NA_1 and 7 for C_CS_NA_1 — so the information object carries the
// value and no information object address. Tracked as #84 and #85.
package e2e

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gythialy/g60870/apci"
	"github.com/gythialy/g60870/link"
	"github.com/gythialy/g60870/profile"
	"github.com/gythialy/g60870/station"
)

var (
	startDTAct    = "68 04 07 00 00 00"
	startDTCon    = "68 04 0b 00 00 00"
	cicActivation = "68 0b 00 00 00 00 64 01 06 00 01 00 14" // QOI 20, no IOA
)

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

// readFor collects every frame that arrives inside d.
func readFor(c net.Conn, d time.Duration) [][]byte {
	var out [][]byte
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		f, err := readFrame(c, time.Until(deadline))
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				break
			}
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

// Interop: a controlled station answers STARTDT, it never starts it. Sending
// act turns it into a second initiator and a conforming master ignores the
// frame, so the session never reaches data transfer (#84).
func TestInteropOutstationLeavesStartDTToTheMaster(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		go serve104(ctx, c)
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	raw, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = raw.Close() }()

	for _, f := range readFor(raw, 300*time.Millisecond) {
		if isU(f, 0x07) {
			t.Fatalf("the outstation opened data transfer itself: % x", f)
		}
	}

	if _, err := raw.Write(mustFrame(t, startDTAct)); err != nil {
		t.Fatalf("write startdt: %v", err)
	}
	con, err := readFrame(raw, 2*time.Second)
	if err != nil {
		t.Fatalf("no STARTDT con after act: %v", err)
	}
	if !isU(con, 0x0b) {
		t.Fatalf("answered act with % x, want a STARTDT con", con)
	}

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

	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		go serve104(ctx, c)
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	raw, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = raw.Close() }()

	if _, err := raw.Write(mustFrame(t, startDTAct)); err != nil {
		t.Fatalf("write startdt: %v", err)
	}
	if _, err := readFrame(raw, 2*time.Second); err != nil {
		t.Fatalf("no STARTDT con: %v", err)
	}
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
		case asdu[0] == 0x64 && cause == 7:
			actcon = true
		case asdu[0] == 0x64 && cause == 10:
			actterm = true
		case asdu[0] != 0x64:
			data = true
		}
	}
	if !actcon || !data || !actterm {
		t.Fatalf("answer to a value-only interrogation: actcon=%v data=%v actterm=%v", actcon, data, actterm)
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
