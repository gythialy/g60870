package station

import (
	"errors"
	"testing"
	"time"

	"github.com/gythialy/go60870/iec"
)

// fakeClock is a manually advanced clock so no test sleeps.
type fakeClock struct{ now time.Time }

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

// commanded is a station whose point 100 is controlled.
func commanded(t *testing.T, opts CommandOptions) (*Outstation, *Store, *fakeClock) {
	t.Helper()
	clock := newFakeClock()
	if opts.Now == nil {
		opts.Now = clock.Now
	}
	o, store := newTestOutstation(t, OutstationOptions{CA: 1, Command: opts})
	if err := store.Add(Point{IOA: 100, Value: &iec.SinglePoint{Val: false}, Group: 1}); err != nil {
		t.Fatalf("add: %v", err)
	}
	return o, store, clock
}

// switchState reports the value of the controlled single point.
func switchState(t *testing.T, store *Store) bool {
	t.Helper()
	p, ok := store.Get(100)
	if !ok {
		t.Fatal("point 100 vanished")
	}
	return p.Value.(*iec.SinglePoint).Val
}

// causes renders the causes of a frame set for readable failures.
func causes(frames []Frame) []iec.Cause {
	out := make([]iec.Cause, len(frames))
	for i, f := range frames {
		out[i] = f.ASDU.Cause
	}
	return out
}

func TestSelectExecuteChangesThePoint(t *testing.T) {
	o, store, _ := commanded(t, CommandOptions{})
	if got := o.Handle(singleCommand(1, 100, true, true)); len(got) != 1 {
		t.Fatalf("select answered with %d frames", len(got))
	} else if got[0].ASDU.Cause.PN || got[0].ASDU.Cause.Reason != iec.COTActivationConfirm {
		t.Fatalf("select answer is %s", got[0].ASDU.Cause)
	}
	if st := o.commands.State(); st != CmdSelected {
		t.Fatalf("state %s, want selected", st)
	}
	if switchState(t, store) {
		t.Fatal("select already changed the point")
	}

	got := o.Handle(singleCommand(1, 100, true, false))
	if len(got) != 2 {
		t.Fatalf("execute answered with %d frames, want ACTCON and ACTTERM", len(got))
	}
	if got[0].ASDU.Cause.Reason != iec.COTActivationConfirm || got[0].ASDU.Cause.PN {
		t.Fatalf("execute ACTCON is %s", got[0].ASDU.Cause)
	}
	if got[1].ASDU.Cause.Reason != iec.COTActivationTerminated {
		t.Fatalf("execute termination is %s", got[1].ASDU.Cause)
	}
	if !switchState(t, store) {
		t.Fatal("execute did not change the point")
	}
	if st := o.commands.State(); st != CmdIdle {
		t.Fatalf("state %s after execute, want idle", st)
	}
}

func TestExecuteMismatchLeavesThePointUntouched(t *testing.T) {
	cases := []struct {
		name     string
		selected bool
		executed bool
		ioa      uint32
	}{
		{"value", true, false, 100},
		{"address", true, true, 101},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o, store, _ := commanded(t, CommandOptions{})
			if err := store.Add(Point{IOA: 101, Value: &iec.SinglePoint{Val: false}, Group: 1}); err != nil {
				t.Fatalf("add: %v", err)
			}
			o.Handle(singleCommand(1, 100, c.selected, true))
			got := o.Handle(singleCommand(1, c.ioa, c.executed, false))
			if len(got) != 1 {
				t.Fatalf("%d frames, want a single negative confirmation", len(got))
			}
			if !got[0].ASDU.Cause.PN {
				t.Fatalf("execute was not rejected: %s", got[0].ASDU.Cause)
			}
			if switchState(t, store) {
				t.Fatal("a rejected execute changed point 100")
			}
			if st := o.commands.State(); st != CmdIdle {
				t.Fatalf("state %s, want idle", st)
			}
		})
	}
}

func TestExecuteWithoutSelectIsRejected(t *testing.T) {
	o, store, _ := commanded(t, CommandOptions{})
	got := o.Handle(singleCommand(1, 100, true, false))
	if len(got) != 1 || !got[0].ASDU.Cause.PN {
		t.Fatalf("answer %v, want a negative confirmation", causes(got))
	}
	if switchState(t, store) {
		t.Fatal("an execute without select changed the point")
	}
}

func TestSelectTimeoutIsRejected(t *testing.T) {
	o, store, clock := commanded(t, CommandOptions{SelectTimeout: time.Second})
	o.Handle(singleCommand(1, 100, true, true))

	clock.Advance(2 * time.Second)
	got := o.Handle(singleCommand(1, 100, true, false))
	if len(got) != 1 || !got[0].ASDU.Cause.PN {
		t.Fatalf("answer %v, want a negative confirmation", causes(got))
	}
	if st := o.commands.State(); st != CmdIdle {
		t.Fatalf("state %s after timeout, want idle", st)
	}
	if _, ok := o.commands.Selection(); ok {
		t.Fatal("an expired selection is still reported")
	}
	if switchState(t, store) {
		t.Fatal("an expired selection still executed")
	}
}

func TestDuplicateExecuteIsRejected(t *testing.T) {
	o, store, _ := commanded(t, CommandOptions{})
	o.Handle(singleCommand(1, 100, true, true))
	if got := o.Handle(singleCommand(1, 100, true, false)); len(got) != 2 {
		t.Fatalf("first execute answered with %d frames", len(got))
	}
	got := o.Handle(singleCommand(1, 100, true, false))
	if len(got) != 1 || !got[0].ASDU.Cause.PN {
		t.Fatalf("duplicate execute answered %v, want a negative confirmation", causes(got))
	}
	if !switchState(t, store) {
		t.Fatal("the first execute was rolled back")
	}
	if o.commands.Faults() != 1 {
		t.Fatalf("faults %d, want 1", o.commands.Faults())
	}
}

func TestDirectExecuteMode(t *testing.T) {
	o, store, _ := commanded(t, CommandOptions{Mode: DirectExecute})
	got := o.Handle(singleCommand(1, 100, true, false))
	if len(got) != 2 {
		t.Fatalf("%d frames, want ACTCON and ACTTERM without a select", len(got))
	}
	if got[0].ASDU.Cause.PN {
		t.Fatal("direct execute was rejected")
	}
	if !switchState(t, store) {
		t.Fatal("direct execute did not change the point")
	}
}

func TestSecondSelectIsRejected(t *testing.T) {
	o, _, _ := commanded(t, CommandOptions{})
	o.Handle(singleCommand(1, 100, true, true))
	got := o.Handle(singleCommand(1, 100, false, true))
	if len(got) != 1 || !got[0].ASDU.Cause.PN {
		t.Fatalf("second select answered %v, want a negative confirmation", causes(got))
	}
	if _, ok := o.commands.Selection(); !ok {
		t.Fatal("the first selection was dropped")
	}
}

func TestNonControllablePointIsRejected(t *testing.T) {
	o, store, _ := commanded(t, CommandOptions{
		Controllable: func(ioa uint32) bool { return ioa != 100 },
	})
	got := o.Handle(singleCommand(1, 100, true, false))
	if len(got) != 1 || !got[0].ASDU.Cause.PN {
		t.Fatalf("answer %v, want a negative confirmation", causes(got))
	}
	if switchState(t, store) {
		t.Fatal("a non-controllable point was written")
	}
}

func TestCommandKindMismatchIsRejected(t *testing.T) {
	o, store, _ := commanded(t, CommandOptions{})
	// A double command against a single point.
	a := &iec.ASDU{
		Type:    iec.CDCNA1,
		Cause:   iec.Cause{Reason: iec.COTActivation},
		CA:      1,
		Objects: []iec.Object{&iec.DoubleCommand{IOA: 100, State: 2}},
	}
	got := o.Handle(a)
	if len(got) != 1 || !got[0].ASDU.Cause.PN {
		t.Fatalf("answer %v, want a negative confirmation", causes(got))
	}
	if switchState(t, store) {
		t.Fatal("a mismatched kind changed the point")
	}
}

func TestCommandTargetMustExist(t *testing.T) {
	o, _, _ := commanded(t, CommandOptions{})
	got := o.Handle(singleCommand(1, 999, true, false))
	if len(got) != 1 || !got[0].ASDU.Cause.PN {
		t.Fatalf("answer %v, want a negative confirmation", causes(got))
	}
	if err := commandFault(o, singleCommand(1, 999, true, false)); !errors.Is(err, ErrUnknownPoint) {
		t.Fatalf("fault %v, want ErrUnknownPoint", err)
	}
}

// commandFault re-runs one command against the controller to expose the reason.
func commandFault(o *Outstation, a *iec.ASDU) error {
	_, _, err := o.commands.Handle(a)
	return err
}

func TestCommandEmitsChangeEvent(t *testing.T) {
	o, store, _ := commanded(t, CommandOptions{Mode: DirectExecute})
	select {
	case <-store.Changes():
	default:
	}
	o.Handle(singleCommand(1, 100, true, false))
	select {
	case c := <-store.Changes():
		if c.Point.IOA != 100 {
			t.Fatalf("change for %d", c.Point.IOA)
		}
		if !c.Point.Value.(*iec.SinglePoint).Val {
			t.Fatal("change carries the old value")
		}
	default:
		t.Fatal("no change published after a confirmed command")
	}
}

func TestCommandAppliesEveryType(t *testing.T) {
	cases := []struct {
		name    string
		point   Point
		command iec.Object
		check   func(any) bool
	}{
		{
			name:    "double",
			point:   Point{IOA: 200, Value: &iec.DoublePoint{Val: 1}},
			command: &iec.DoubleCommand{IOA: 200, State: 2},
			check:   func(v any) bool { return v.(*iec.DoublePoint).Val == 2 },
		},
		{
			name:    "step",
			point:   Point{IOA: 201, Value: &iec.StepPosition{Val: 0}},
			command: &iec.RegulatingStep{IOA: 201, Step: 2},
			check:   func(v any) bool { return v.(*iec.StepPosition).Val == 2 },
		},
		{
			name:    "normalized setpoint",
			point:   Point{IOA: 202, Value: &iec.Normalized{Val: 0}},
			command: &iec.Setpoint{IOA: 202, Kind: iec.KindNormalized, N: -1234},
			check:   func(v any) bool { return v.(*iec.Normalized).Val == -1234 },
		},
		{
			name:    "scaled setpoint",
			point:   Point{IOA: 203, Value: &iec.Scaled{Val: 0}},
			command: &iec.Setpoint{IOA: 203, Kind: iec.KindScaled, S: 4321},
			check:   func(v any) bool { return v.(*iec.Scaled).Val == 4321 },
		},
		{
			name:    "float setpoint",
			point:   Point{IOA: 204, Value: &iec.Float{Val: 0}},
			command: &iec.Setpoint{IOA: 204, Kind: iec.KindFloat, F: 2.5},
			check:   func(v any) bool { return v.(*iec.Float).Val == 2.5 },
		},
		{
			name:    "bitstring",
			point:   Point{IOA: 205, Value: &iec.Bitstring32{Val: 0}},
			command: &iec.BitstringCommand{IOA: 205, Val: 0xabcd},
			check:   func(v any) bool { return v.(*iec.Bitstring32).Val == 0xabcd },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o, store, _ := commanded(t, CommandOptions{Mode: DirectExecute})
			p := c.point
			p.Group = 1
			if err := store.Add(p); err != nil {
				t.Fatalf("add: %v", err)
			}
			typ, err := commandType(c.command)
			if err != nil {
				t.Fatalf("command type: %v", err)
			}
			got := o.Handle(&iec.ASDU{
				Type:    typ,
				Cause:   iec.Cause{Reason: iec.COTActivation},
				CA:      1,
				Objects: []iec.Object{c.command},
			})
			if len(got) != 2 || got[0].ASDU.Cause.PN {
				t.Fatalf("answer %v, want a positive ACTCON and an ACTTERM", causes(got))
			}
			p, ok := store.Get(c.point.IOA)
			if !ok || !c.check(p.Value) {
				t.Fatalf("point value %v was not updated", p.Value)
			}
		})
	}
}

func TestSetpointSelectExecute(t *testing.T) {
	o, store, _ := commanded(t, CommandOptions{})
	if err := store.Add(Point{IOA: 300, Value: &iec.Scaled{}, Group: 1}); err != nil {
		t.Fatalf("add: %v", err)
	}
	sel := &iec.ASDU{Type: iec.CSENB1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.Setpoint{IOA: 300, Kind: iec.KindScaled, S: 11,
			Qual: iec.SetpointQualifier{Select: true}}}}
	exe := &iec.ASDU{Type: iec.CSENB1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1,
		Objects: []iec.Object{&iec.Setpoint{IOA: 300, Kind: iec.KindScaled, S: 11}}}

	if got := o.Handle(sel); len(got) != 1 || got[0].ASDU.Cause.PN {
		t.Fatalf("select answer %v", causes(got))
	}
	if got := o.Handle(exe); len(got) != 2 || got[0].ASDU.Cause.PN {
		t.Fatalf("execute answer %v", causes(got))
	}
	p, _ := store.Get(300)
	if p.Value.(*iec.Scaled).Val != 11 {
		t.Fatalf("setpoint value %d, want 11", p.Value.(*iec.Scaled).Val)
	}

	// A different value must not match the (already consumed) selection.
	if got := o.Handle(exe); len(got) != 1 || !got[0].ASDU.Cause.PN {
		t.Fatalf("second execute answer %v, want a rejection", causes(got))
	}
}

func TestCommandWithWrongObjectCountIsRejected(t *testing.T) {
	o, _, _ := commanded(t, CommandOptions{})
	got := o.Handle(&iec.ASDU{Type: iec.CSCNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1})
	if len(got) != 1 || !got[0].ASDU.Cause.PN {
		t.Fatalf("answer %v, want a negative confirmation", causes(got))
	}
}

func TestCommandStateStrings(t *testing.T) {
	cases := map[CommandState]string{CmdIdle: "idle", CmdSelected: "selected", CmdExecuted: "executed"}
	for st, want := range cases {
		if got := st.String(); got != want {
			t.Fatalf("state %d is %q, want %q", st, got, want)
		}
	}
	if CommandState(9).String() != "invalid" {
		t.Fatal("an unknown state is not reported")
	}
}
