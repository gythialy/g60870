package station

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/link"
)

// masterFor builds a master over a fake link plus the stop channel of a
// responder that answers the initialisation handshake.
func masterFor(t *testing.T, opts MasterOptions, reply func(*iec.ASDU) []*iec.ASDU) (*Master, *fakeConn) {
	t.Helper()
	if opts.CA == 0 {
		opts.CA = 1
	}
	if opts.Timeout == 0 {
		opts.Timeout = 500 * time.Millisecond
	}
	conn := newFakeConn()
	m, err := NewMaster(conn, opts)
	if err != nil {
		t.Fatalf("new master: %v", err)
	}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	t.Cleanup(func() { _ = m.Close() })
	if reply != nil {
		conn.responder(t, fields(), stop, reply)
	}
	return m, conn
}

// ack answers an activation request positively.
func ack(a *iec.ASDU) []*iec.ASDU {
	return []*iec.ASDU{confirmASDU(a.CA, a.Type, a.Objects[0], iec.COTActivationConfirm, false)}
}

// nack answers an activation request negatively.
func nack(a *iec.ASDU) []*iec.ASDU {
	return []*iec.ASDU{confirmASDU(a.CA, a.Type, a.Objects[0], iec.COTActivationConfirm, true)}
}

// finishInterrogation answers an interrogation with a confirmation and a
// termination.
func finishInterrogation(a *iec.ASDU) []*iec.ASDU {
	return []*iec.ASDU{
		confirmASDU(a.CA, a.Type, a.Objects[0], iec.COTActivationConfirm, false),
		confirmASDU(a.CA, a.Type, a.Objects[0], iec.COTActivationTerminated, false),
	}
}

// outstationReply is the answer of a healthy 104 outstation.
func outstationReply(a *iec.ASDU) []*iec.ASDU {
	if a.Type == iec.CICNA1 {
		return finishInterrogation(a)
	}
	return ack(a)
}

func TestMasterInitialisation104(t *testing.T) {
	m, conn := masterFor(t, MasterOptions{CA: 1, Protocol: Proto104}, outstationReply)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	sent := conn.decoded(t, fields())
	if len(sent) != 2 {
		t.Fatalf("%d frames sent during initialisation, want 2", len(sent))
	}
	if sent[0].Type != iec.CICNA1 || sent[0].Cause.Reason != iec.COTActivation {
		t.Fatalf("first frame is %s %s, want the interrogation", sent[0].Type, sent[0].Cause)
	}
	if sent[1].Type != iec.CCSNA1 || sent[1].Cause.Reason != iec.COTActivation {
		t.Fatalf("second frame is %s %s, want the clock sync", sent[1].Type, sent[1].Cause)
	}
}

func TestMasterInitialisation101SkipsClockSync(t *testing.T) {
	m, conn := masterFor(t, MasterOptions{CA: 1, Protocol: Proto101}, outstationReply)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	sent := conn.decoded(t, fields())
	if len(sent) != 1 {
		t.Fatalf("%d frames sent, want the interrogation only", len(sent))
	}
	if sent[0].Type != iec.CICNA1 {
		t.Fatalf("frame is %s, want the interrogation", sent[0].Type)
	}
}

func TestMasterInitialisationNamesTheFailingStep(t *testing.T) {
	cases := []struct {
		name  string
		proto Protocol
		setup func(*fakeConn, *MasterOptions)
		reply func(*iec.ASDU) []*iec.ASDU
		step  string
		want  error
	}{
		{
			name:  "startdt fails",
			proto: Proto104,
			setup: func(c *fakeConn, _ *MasterOptions) { c.startErr = link.ErrTimeout },
			step:  StepStartDT,
			want:  link.ErrTimeout,
		},
		{
			name:  "link reset fails",
			proto: Proto101,
			setup: func(c *fakeConn, _ *MasterOptions) { c.startErr = link.ErrTimeout },
			step:  StepLinkReset,
			want:  link.ErrTimeout,
		},
		{
			name:  "interrogation times out",
			proto: Proto104,
			setup: func(_ *fakeConn, o *MasterOptions) { o.Timeout = 150 * time.Millisecond },
			reply: func(*iec.ASDU) []*iec.ASDU { return nil },
			step:  StepInterrogation,
			want:  ErrInitTimeout,
		},
		{
			name:  "interrogation is refused",
			proto: Proto104,
			reply: func(a *iec.ASDU) []*iec.ASDU { return nack(a) },
			step:  StepInterrogation,
			want:  ErrRefused,
		},
		{
			name:  "clock sync is refused",
			proto: Proto104,
			reply: func(a *iec.ASDU) []*iec.ASDU {
				if a.Type == iec.CICNA1 {
					return finishInterrogation(a)
				}
				return nack(a)
			},
			step: StepClockSync,
			want: ErrRefused,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			opts := MasterOptions{CA: 1, Protocol: c.proto, Timeout: 500 * time.Millisecond}
			conn := newFakeConn()
			if c.setup != nil {
				c.setup(conn, &opts)
			}
			m, err := NewMaster(conn, opts)
			if err != nil {
				t.Fatalf("new master: %v", err)
			}
			stop := make(chan struct{})
			t.Cleanup(func() { close(stop) })
			t.Cleanup(func() { _ = m.Close() })
			if c.reply != nil {
				conn.responder(t, fields(), stop, c.reply)
			}
			err = m.Start(context.Background())
			var initErr *InitError
			if !errors.As(err, &initErr) {
				t.Fatalf("error %v, want an InitError", err)
			}
			if initErr.Step != c.step {
				t.Fatalf("step %q, want %q", initErr.Step, c.step)
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("error %v does not wrap %v", err, c.want)
			}
		})
	}
}

func TestMasterClockSyncCanBeSkipped(t *testing.T) {
	m, conn := masterFor(t, MasterOptions{CA: 1, SkipClockSync: true}, outstationReply)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if sent := conn.decoded(t, fields()); len(sent) != 1 {
		t.Fatalf("%d frames sent, want the interrogation only", len(sent))
	}
}

func TestMasterInterrogateUsesTheQualifier(t *testing.T) {
	m, conn := masterFor(t, MasterOptions{CA: 4}, outstationReply)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := m.Interrogate(context.Background(), QOIGroup1); err != nil {
		t.Fatalf("interrogate: %v", err)
	}
	sent := conn.decoded(t, fields())
	last := sent[len(sent)-1]
	obj, ok := last.Objects[0].(*iec.Interrogation)
	if !ok {
		t.Fatalf("frame carries %T", last.Objects[0])
	}
	if obj.QOI != QOIGroup1 || last.CA != 4 {
		t.Fatalf("interrogation QOI %d CA %d", obj.QOI, last.CA)
	}
}

func TestMasterSelectAndExecuteSetTheQualifier(t *testing.T) {
	m, conn := masterFor(t, MasterOptions{CA: 1}, outstationReply)
	ctx := context.Background()
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	cmd := &iec.SingleCommand{IOA: 100, On: true}
	if err := m.Select(ctx, cmd); err != nil {
		t.Fatalf("select: %v", err)
	}
	if err := m.Execute(ctx, cmd); err != nil {
		t.Fatalf("execute: %v", err)
	}
	sent := conn.decoded(t, fields())
	sel := sent[len(sent)-2]
	exe := sent[len(sent)-1]
	if sel.Type != iec.CSCNA1 || exe.Type != iec.CSCNA1 {
		t.Fatalf("frames are %s and %s", sel.Type, exe.Type)
	}
	if !sel.Objects[0].(*iec.SingleCommand).Qual.Select {
		t.Fatal("select did not set the select qualifier")
	}
	if exe.Objects[0].(*iec.SingleCommand).Qual.Select {
		t.Fatal("execute kept the select qualifier")
	}
	if got := exe.Objects[0].(*iec.SingleCommand); !got.On || got.IOA != 100 {
		t.Fatalf("execute carries %+v", got)
	}
	// The caller's object is not mutated by the qualifier handling.
	if cmd.Qual.Select {
		t.Fatal("Select mutated the caller's command")
	}
}

func TestMasterRefusedInterrogationIsAnError(t *testing.T) {
	var requests atomic.Int32
	reply := func(a *iec.ASDU) []*iec.ASDU {
		if a.Type != iec.CICNA1 {
			return ack(a)
		}
		if requests.Add(1) == 1 {
			return finishInterrogation(a)
		}
		return nack(a)
	}
	m, _ := masterFor(t, MasterOptions{CA: 1}, reply)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := m.Interrogate(context.Background(), QOIStation); !errors.Is(err, ErrRefused) {
		t.Fatalf("interrogate: %v, want ErrRefused", err)
	}
}

func TestMasterFailedLinkCompletesWaiters(t *testing.T) {
	var requests atomic.Int32
	reply := func(a *iec.ASDU) []*iec.ASDU {
		if a.Type == iec.CICNA1 && requests.Add(1) == 1 {
			return finishInterrogation(a)
		}
		if a.Type == iec.CCSNA1 {
			return ack(a)
		}
		return nil // the second interrogation is left unanswered
	}
	m, conn := masterFor(t, MasterOptions{CA: 1, Timeout: 5 * time.Second}, reply)
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}

	before := conn.sentCount()
	errCh := make(chan error, 1)
	go func() { errCh <- m.Interrogate(context.Background(), QOIStation) }()
	conn.waitSent(t, before+1) // the request has left the master
	conn.recv <- link.Event{Kind: link.EventLinkDown, Err: link.ErrClosed}

	select {
	case err := <-errCh:
		if !errors.Is(err, link.ErrClosed) {
			t.Fatalf("interrogate: %v, want the link error", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("a link failure did not complete the waiter")
	}
}

func TestMasterCommandTypes(t *testing.T) {
	// C_BO_NA_1 carries no qualifier octet, so it cannot be selected.
	cases := []struct {
		name       string
		command    iec.Object
		want       iec.TypeID
		selectable bool
	}{
		{"single", &iec.SingleCommand{IOA: 100, On: true}, iec.CSCNA1, true},
		{"double", &iec.DoubleCommand{IOA: 100, State: 2}, iec.CDCNA1, true},
		{"step", &iec.RegulatingStep{IOA: 100, Step: 1}, iec.CRCNA1, true},
		{"normalized", &iec.Setpoint{IOA: 100, Kind: iec.KindNormalized, N: 10}, iec.CSENA1, true},
		{"scaled", &iec.Setpoint{IOA: 100, Kind: iec.KindScaled, S: 10}, iec.CSENB1, true},
		{"float", &iec.Setpoint{IOA: 100, Kind: iec.KindFloat, F: 1.5}, iec.CSENC1, true},
		{"bitstring", &iec.BitstringCommand{IOA: 100, Val: 3}, iec.CBONA1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, conn := masterFor(t, MasterOptions{CA: 1}, outstationReply)
			ctx := context.Background()
			if err := m.Start(ctx); err != nil {
				t.Fatalf("start: %v", err)
			}
			if err := m.Select(ctx, c.command); err != nil {
				t.Fatalf("select: %v", err)
			}
			if err := m.Execute(ctx, c.command); err != nil {
				t.Fatalf("execute: %v", err)
			}
			sent := conn.decoded(t, fields())
			if len(sent) != 4 {
				t.Fatalf("%d frames, want the two init frames and the two commands", len(sent))
			}
			sel, exe := sent[2], sent[3]
			if sel.Type != c.want || exe.Type != c.want {
				t.Fatalf("frames are %s, want %s", sel.Type, c.want)
			}
			if c.selectable && (!commandQualifier(t, sel) || commandQualifier(t, exe)) {
				t.Fatal("the select qualifier is not set on the select and cleared on the execute")
			}
		})
	}
}

// commandQualifier reports the select bit of a command ASDU's first object.
func commandQualifier(t *testing.T, a *iec.ASDU) bool {
	t.Helper()
	switch x := a.Objects[0].(type) {
	case *iec.SingleCommand:
		return x.Qual.Select
	case *iec.DoubleCommand:
		return x.Qual.Select
	case *iec.RegulatingStep:
		return x.Qual.Select
	case *iec.Setpoint:
		return x.Qual.Select
	default:
		return false
	}
}

func TestMasterRejectsUnknownCommandObjects(t *testing.T) {
	m, _ := masterFor(t, MasterOptions{CA: 1}, ack)
	if err := m.Select(context.Background(), &iec.Read{IOA: 1}); !errors.Is(err, ErrBadCommand) {
		t.Fatalf("select: %v, want ErrBadCommand", err)
	}
	if _, err := commandType(&iec.Setpoint{Kind: 9}); !errors.Is(err, ErrBadCommand) {
		t.Fatalf("setpoint type: %v, want ErrBadCommand", err)
	}
}

func TestInitErrorMessageNamesTheStep(t *testing.T) {
	err := &InitError{Step: StepClockSync, Err: ErrInitTimeout}
	if got := err.Error(); !strings.Contains(got, StepClockSync) || !strings.Contains(got, ErrInitTimeout.Error()) {
		t.Fatalf("message %q does not name the step and the cause", got)
	}
	if !errors.Is(err, ErrInitTimeout) {
		t.Fatal("InitError does not unwrap")
	}
}

func TestMasterStoppedTransferFailsWaiters(t *testing.T) {
	var requests atomic.Int32
	m, conn := masterFor(t, MasterOptions{CA: 1, Timeout: 5 * time.Second}, func(a *iec.ASDU) []*iec.ASDU {
		switch {
		case a.Type == iec.CCSNA1:
			return ack(a)
		case a.Type == iec.CICNA1 && requests.Add(1) == 1:
			return finishInterrogation(a)
		default:
			return nil // the second interrogation is left unanswered
		}
	})
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	before := conn.sentCount()
	errCh := make(chan error, 1)
	go func() { errCh <- m.Interrogate(context.Background(), QOIStation) }()
	conn.waitSent(t, before+1)
	conn.recv <- link.Event{Kind: link.EventTransferStopped}

	select {
	case err := <-errCh:
		if !errors.Is(err, link.ErrStopped) {
			t.Fatalf("interrogate: %v, want ErrStopped", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("STOPDT did not complete the waiter")
	}
}
