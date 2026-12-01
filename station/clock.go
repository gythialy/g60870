package station

import (
	"errors"
	"fmt"
	"time"

	"github.com/gythialy/go60870/iec"
)

// Clock synchronisation errors.
var (
	// ErrClockDeviation reports a deviation above the configured threshold.
	ErrClockDeviation = errors.New("station: clock deviation above threshold")
	// ErrClockWrite reports a clock that could not be adjusted.
	ErrClockWrite = errors.New("station: clock not writable")
	// ErrNoSetter reports ClockAccept without a Setter.
	ErrNoSetter = errors.New("station: clock policy accepts but has no setter")
)

// ClockMode selects what a C_CS_NA_1 request does to the local clock.
type ClockMode uint8

// Clock policies.
const (
	// ClockRecord reports the deviation and never touches the local clock.
	ClockRecord ClockMode = iota
	// ClockAccept adjusts the local clock through the configured Setter.
	ClockAccept
)

// String returns the policy name.
func (m ClockMode) String() string {
	switch m {
	case ClockRecord:
		return "record"
	case ClockAccept:
		return "accept"
	default:
		return "invalid"
	}
}

// Setter writes the local clock.
type Setter interface {
	Set(time.Time) error
}

// SetterFunc adapts a function to Setter.
type SetterFunc func(time.Time) error

// Set calls the wrapped function.
func (f SetterFunc) Set(t time.Time) error { return f(t) }

// ClockOptions configures clock synchronisation.
type ClockOptions struct {
	// Mode selects accept or record-only.
	Mode ClockMode
	// MaxDeviation rejects requests above this distance from the local clock.
	// Zero means unlimited.
	MaxDeviation time.Duration
	// Setter is required by ClockAccept.
	Setter Setter
	// Now is the clock compared against the request. Defaults to time.Now.
	Now func() time.Time
}

func (o ClockOptions) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// ClockResult reports what one clock synchronisation request did.
type ClockResult struct {
	Now       time.Time     // local time when the request was handled
	Requested time.Time     // time the master sent
	Deviation time.Duration // requested minus local
	Applied   bool          // the local clock was adjusted
	Mode      ClockMode
}

// clockSync applies the configured clock policy. It owns no goroutine.
type clockSync struct {
	opts ClockOptions
}

// newClockSync returns the handler for opts.
func newClockSync(opts ClockOptions) *clockSync { return &clockSync{opts: opts} }

// handle evaluates one C_CS_NA_1 request and returns the cause to answer with
// plus the record of what happened. A negative cause asks for a rejection.
func (c *clockSync) handle(requested time.Time) (ClockResult, error) {
	now := c.opts.now()
	res := ClockResult{Now: now, Requested: requested, Deviation: requested.Sub(now), Mode: c.opts.Mode}
	if c.opts.MaxDeviation > 0 {
		dev := res.Deviation
		if dev < 0 {
			dev = -dev
		}
		if dev > c.opts.MaxDeviation {
			return res, fmt.Errorf("%w: %s", ErrClockDeviation, res.Deviation)
		}
	}
	if c.opts.Mode == ClockRecord {
		return res, nil
	}
	if c.opts.Setter == nil {
		return res, ErrNoSetter
	}
	if err := c.opts.Setter.Set(requested); err != nil {
		return res, fmt.Errorf("%w: %v", ErrClockWrite, err)
	}
	res.Applied = true
	return res, nil
}

// clockSyncObject extracts the requested time from a C_CS_NA_1 ASDU.
func clockSyncObject(a *iec.ASDU) (iec.Object, time.Time, error) {
	if len(a.Objects) != 1 {
		return nil, time.Time{}, fmt.Errorf("%w: %d objects", ErrBadCommand, len(a.Objects))
	}
	obj, ok := a.Objects[0].(*iec.ClockSync)
	if !ok {
		return nil, time.Time{}, fmt.Errorf("%w: %T", ErrBadCommand, a.Objects[0])
	}
	return obj, obj.T.At, nil
}
