// The same contract as interop_contract_test.go, driven by a mature third-party
// stack instead of literal frames: go-iecp5 (github.com/thinkgos/go-iecp5,
// LGPL-3.0, test-only) is a port of lib60870 and the reference Go 104
// implementation. A hand-built frame can only restate what this library already
// believes; a peer written against the standard can disagree, and that is the
// difference that turned #84 and #85 into week-long blind spots.
package e2e

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/thinkgos/go-iecp5/asdu"
	"github.com/thinkgos/go-iecp5/cs104"

	"github.com/gythialy/g60870/apci"
	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/profile"
	"github.com/gythialy/g60870/station"
)

// tpClient is the go-iecp5 client handler: it records what the peer answered.
type tpClient struct {
	mu   sync.Mutex
	seen []*asdu.ASDU
}

func (c *tpClient) record(a *asdu.ASDU) error {
	c.mu.Lock()
	c.seen = append(c.seen, a)
	c.mu.Unlock()
	return nil
}

func (c *tpClient) InterrogationHandler(_ asdu.Connect, a *asdu.ASDU) error { return c.record(a) }
func (c *tpClient) CounterInterrogationHandler(_ asdu.Connect, a *asdu.ASDU) error {
	return c.record(a)
}
func (c *tpClient) ReadHandler(_ asdu.Connect, a *asdu.ASDU) error         { return c.record(a) }
func (c *tpClient) TestCommandHandler(_ asdu.Connect, a *asdu.ASDU) error  { return c.record(a) }
func (c *tpClient) ClockSyncHandler(_ asdu.Connect, a *asdu.ASDU) error    { return c.record(a) }
func (c *tpClient) ResetProcessHandler(_ asdu.Connect, a *asdu.ASDU) error { return c.record(a) }
func (c *tpClient) DelayAcquisitionHandler(_ asdu.Connect, a *asdu.ASDU) error {
	return c.record(a)
}
func (c *tpClient) ASDUHandler(_ asdu.Connect, a *asdu.ASDU) error { return c.record(a) }

// waitFor returns the first recorded ASDU of type want.
func (c *tpClient) waitFor(t *testing.T, want asdu.TypeID, d time.Duration) *asdu.ASDU {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for _, a := range c.seen {
			if a.Type == want {
				c.mu.Unlock()
				return a
			}
		}
		c.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the peer never answered with %s", want)
	return nil
}

// tpServer is the go-iecp5 server handler: it answers an interrogation with one
// single point, the way an outstation does.
type tpServer struct{}

func (s *tpServer) InterrogationHandler(c asdu.Connect, a *asdu.ASDU, _ asdu.QualifierOfInterrogation) error {
	if err := a.SendReplyMirror(c, asdu.ActivationCon); err != nil {
		return err
	}
	if err := asdu.Single(c, false, asdu.CauseOfTransmission{Cause: asdu.InterrogatedByStation}, 1,
		asdu.SinglePointInfo{Ioa: 1, Value: true}); err != nil {
		return err
	}
	return a.SendReplyMirror(c, asdu.ActivationTerm)
}

func (s *tpServer) CounterInterrogationHandler(asdu.Connect, *asdu.ASDU, asdu.QualifierCountCall) error {
	return nil
}
func (s *tpServer) ReadHandler(asdu.Connect, *asdu.ASDU, asdu.InfoObjAddr) error { return nil }
func (s *tpServer) ClockSyncHandler(asdu.Connect, *asdu.ASDU, time.Time) error   { return nil }
func (s *tpServer) ResetProcessHandler(asdu.Connect, *asdu.ASDU, asdu.QualifierOfResetProcessCmd) error {
	return nil
}
func (s *tpServer) DelayAcquisitionHandler(asdu.Connect, *asdu.ASDU, uint16) error { return nil }
func (s *tpServer) ASDUHandler(asdu.Connect, *asdu.ASDU) error                     { return nil }

// newTPClient builds a go-iecp5 client for addr and opens data transfer. It
// returns once the peer's M_EI_NA_1 says the transfer is up: the client refuses
// to send an ASDU before that ("server is not active").
func newTPClient(t *testing.T, addr string, h *tpClient) *cs104.Client {
	t.Helper()
	opt := cs104.NewOption()
	if err := opt.AddRemoteServer(addr); err != nil {
		t.Fatalf("remote server: %v", err)
	}
	opt.SetAutoReconnect(false)
	cli := cs104.NewClient(h, opt)
	cli.SetOnConnectHandler(func(c *cs104.Client) {
		// The client is the controlling station, so STARTDT is its job (#84).
		c.SendStartDt()
	})
	if err := cli.Start(); err != nil {
		t.Fatalf("client start: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	h.waitFor(t, asdu.M_EI_NA_1, 5*time.Second)
	return cli
}

// freeTCPAddr reserves a loopback port and releases it. go-iecp5's Server binds
// inside ListenAndServer and reports no address, so the port is chosen here.
func freeTCPAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("release port: %v", err)
	}
	return addr
}

// waitTCP waits until something accepts on addr.
func waitTCP(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("nothing listens on %s", addr)
}

// Third-party client -> our outstation: a go-iecp5 master opens STARTDT and an
// interrogation against a station built by this library (#84, #85).
func TestThirdPartyClientInterrogatesOurOutstation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	// go-iecp5 writes an information object address for every type and its
	// decoder requires one, so the station answers in that form here.
	addr, _ := observedOutstationAt(ctx, t, iec.EncodeOptions{SystemIOA: true})

	h := &tpClient{}
	cli := newTPClient(t, addr, h)
	if err := cli.InterrogationCmd(asdu.CauseOfTransmission{Cause: asdu.Activation}, 1, asdu.QOIStation); err != nil {
		t.Fatalf("interrogation: %v", err)
	}

	got := h.waitFor(t, asdu.M_SP_NA_1, 5*time.Second)
	if got.Coa.Cause != asdu.InterrogatedByStation {
		t.Fatalf("single point arrived with cause %d, want interrogated by station", got.Coa.Cause)
	}
	// Decode the element with the peer's own reader: our octets, their parser.
	points := got.GetSinglePoint()
	if len(points) == 0 || points[0].Ioa != 1 || !points[0].Value {
		t.Fatalf("the peer read %+v, want IOA 1 on", points)
	}
}

// Third-party server -> our master: a go-iecp5 outstation answers an
// interrogation, and its value-only actterm has to close our own (#85).
func TestThirdPartyServerAnswersOurMaster(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	addr := freeTCPAddr(t)
	srv := cs104.NewServer(&tpServer{})
	srv.SetParams(asdu.ParamsWide)
	go srv.ListenAndServer(addr)
	defer func() { _ = srv.Close() }()
	waitTCP(t, addr)

	conn, err := apci.Dial(ctx, addr, apci.Options{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	var mu sync.Mutex
	var seen []*iec.ASDU
	m, err := station.NewMaster(conn, station.MasterOptions{
		CA:       1,
		Fields:   profile.DL5104.Fields(),
		Encode:   iec.EncodeOptions{SystemIOA: true},
		Protocol: station.Proto104,
		// The peer answers no clock sync, so the sequence stops at the
		// interrogation.
		InitSteps: []station.InitStep{station.StepStartDT, station.StepInterrogation},
		OnASDU: func(a *iec.ASDU) {
			mu.Lock()
			seen = append(seen, a)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("master: %v", err)
	}
	defer func() { _ = m.Close() }()

	// Start runs STARTDT and the interrogation; a value-only actterm from the
	// peer is what makes it return.
	if err := m.Start(ctx); err != nil {
		t.Fatalf("interrogation against a go-iecp5 outstation: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, a := range seen {
		if a.Type == iec.MSPNA1 {
			return
		}
	}
	t.Fatalf("%d ASDUs came back, none of them M_SP_NA_1", len(seen))
}

// Third-party client -> our outstation: P_ME_NA_1 carries the value before the
// qualifier (§7.3.5, issue #90). The peer builds the frame.
func TestThirdPartyParameterKeepsItsBodyOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	addr, log := observedOutstationAt(ctx, t, iec.EncodeOptions{SystemIOA: true})
	h := &tpClient{}
	cli := newTPClient(t, addr, h)
	if err := asdu.ParameterNormal(cli,
		asdu.CauseOfTransmission{Cause: asdu.Activation}, 1,
		asdu.ParameterNormalInfo{
			Ioa:   7,
			Value: -1000,
			Qpm:   asdu.QualifierOfParameterMV{Category: asdu.QPMThreshold},
		}); err != nil {
		t.Fatalf("parameter: %v", err)
	}

	got := log.nextOf(t, iec.PMENA1, 5*time.Second)
	param, ok := got.Objects[0].(*iec.Parameter)
	if !ok {
		t.Fatalf("decoded %T, want *iec.Parameter", got.Objects[0])
	}
	if param.IOA != 7 {
		t.Fatalf("decoded IOA %d, want 7: a parameter is addressed", param.IOA)
	}
	if param.N != -1000 || param.Qual != byte(asdu.QualifierOfParameterMV{Category: asdu.QPMThreshold}.Value()) {
		t.Fatalf("decoded N=%d qual=%d, want -1000/1: the value and the qualifier are swapped",
			param.N, param.Qual)
	}

	// The other direction: the peer reads the parameter back, so our encoder has
	// to put the address in front of the value for the peer's reader to find it.
	if err := cli.ReadCmd(asdu.CauseOfTransmission{Cause: asdu.Request}, 1, 7); err != nil {
		t.Fatalf("read: %v", err)
	}
	answer := h.waitFor(t, asdu.P_ME_NA_1, 5*time.Second)
	info := answer.GetParameterNormal()
	if info.Ioa != 7 || info.Value != -1000 || info.Qpm.Category != asdu.QPMThreshold {
		t.Fatalf("the peer read %+v, want IOA 7, -1000, threshold", info)
	}
}
