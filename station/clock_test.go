package station

import (
	"errors"
	"testing"
	"time"

	"github.com/gythialy/go60870/iec"
)

// clockRequest builds a C_CS_NA_1 activation carrying t.
func clockRequest(ca uint16, t time.Time) *iec.ASDU {
	return &iec.ASDU{
		Type:    iec.CCSNA1,
		Cause:   iec.Cause{Reason: iec.COTActivation},
		CA:      ca,
		Objects: []iec.Object{&iec.ClockSync{IOA: 0, T: iec.CP56From(t)}},
	}
}

// recorded collects what the setter was asked to apply.
type recorded struct {
	calls []time.Time
	err   error
}

func (r *recorded) set(t time.Time) error {
	r.calls = append(r.calls, t)
	return r.err
}

func TestClockAcceptAdjustsTheClock(t *testing.T) {
	clock := newFakeClock()
	setter := &recorded{}
	o, _ := newTestOutstation(t, OutstationOptions{CA: 1, Clock: ClockOptions{
		Mode:   ClockAccept,
		Setter: SetterFunc(setter.set),
		Now:    clock.Now,
	}})
	requested := clock.Now().Add(90 * time.Millisecond)
	frames := o.Handle(clockRequest(1, requested))
	if len(frames) != 1 || frames[0].ASDU.Cause.PN {
		t.Fatalf("answer %v, want a positive confirmation", causes(frames))
	}
	if len(setter.calls) != 1 {
		t.Fatalf("setter called %d times, want 1", len(setter.calls))
	}
	if got := setter.calls[0].UnixMilli(); got != requested.UnixMilli() {
		t.Fatalf("setter got %d, want %d", got, requested.UnixMilli())
	}
	res := o.LastClock()
	if !res.Applied || res.Mode != ClockAccept {
		t.Fatalf("result %+v, want an applied accept", res)
	}
	if want := 90 * time.Millisecond; res.Deviation != want {
		t.Fatalf("deviation %s, want %s", res.Deviation, want)
	}
}

func TestClockRecordOnlyReportsDeviation(t *testing.T) {
	clock := newFakeClock()
	setter := &recorded{}
	o, _ := newTestOutstation(t, OutstationOptions{CA: 1, Clock: ClockOptions{
		Mode:   ClockRecord,
		Setter: SetterFunc(setter.set),
		Now:    clock.Now,
	}})
	requested := clock.Now().Add(-3 * time.Second)
	frames := o.Handle(clockRequest(1, requested))
	if len(frames) != 1 || frames[0].ASDU.Cause.PN {
		t.Fatalf("answer %v, want a positive confirmation", causes(frames))
	}
	if len(setter.calls) != 0 {
		t.Fatal("the record-only policy wrote the clock")
	}
	res := o.LastClock()
	if res.Applied {
		t.Fatal("record-only policy reports an adjustment")
	}
	if res.Deviation != -3*time.Second {
		t.Fatalf("deviation %s, want -3s", res.Deviation)
	}
}

func TestClockRejectsLargeDeviation(t *testing.T) {
	clock := newFakeClock()
	setter := &recorded{}
	o, _ := newTestOutstation(t, OutstationOptions{CA: 1, Clock: ClockOptions{
		Mode:         ClockAccept,
		MaxDeviation: time.Second,
		Setter:       SetterFunc(setter.set),
		Now:          clock.Now,
	}})
	frames := o.Handle(clockRequest(1, clock.Now().Add(5*time.Second)))
	if len(frames) != 1 || !frames[0].ASDU.Cause.PN {
		t.Fatalf("answer %v, want a negative confirmation", causes(frames))
	}
	if len(setter.calls) != 0 {
		t.Fatal("a rejected request adjusted the clock")
	}
	if res := o.LastClock(); res.Applied || res.Deviation != 5*time.Second {
		t.Fatalf("result %+v", res)
	}
}

func TestClockPolicyErrors(t *testing.T) {
	clock := newFakeClock()
	deviation := newClockSync(ClockOptions{Mode: ClockAccept, MaxDeviation: time.Second,
		Setter: SetterFunc((&recorded{}).set), Now: clock.Now})
	if _, err := deviation.handle(clock.Now().Add(-2 * time.Second)); !errors.Is(err, ErrClockDeviation) {
		t.Fatalf("got %v, want ErrClockDeviation", err)
	}

	noSetter := newClockSync(ClockOptions{Mode: ClockAccept, Now: clock.Now})
	if _, err := noSetter.handle(clock.Now()); !errors.Is(err, ErrNoSetter) {
		t.Fatalf("got %v, want ErrNoSetter", err)
	}

	broken := newClockSync(ClockOptions{Mode: ClockAccept, Now: clock.Now,
		Setter: SetterFunc((&recorded{err: errors.New("read-only clock")}).set)})
	if _, err := broken.handle(clock.Now()); !errors.Is(err, ErrClockWrite) {
		t.Fatalf("got %v, want ErrClockWrite", err)
	}
}

func TestClockSyncWithoutAnObjectIsIgnored(t *testing.T) {
	o, _ := newTestOutstation(t, OutstationOptions{CA: 1})
	a := &iec.ASDU{Type: iec.CCSNA1, Cause: iec.Cause{Reason: iec.COTActivation}, CA: 1}
	if frames := o.Handle(a); frames != nil {
		t.Fatalf("answer %v, want none", causes(frames))
	}
	if o.Stats().Unhandled != 1 {
		t.Fatalf("unhandled %d, want 1", o.Stats().Unhandled)
	}
}
