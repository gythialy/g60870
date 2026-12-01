package redundancy

import (
	"context"
	"fmt"
	"time"

	"github.com/gythialy/go60870/link"
)

// Documented defaults (architecture §10). They are starting points for field
// tuning, not protocol requirements.
const (
	// DefaultFailures is N, the consecutive failure count that triggers a
	// switchover or marks a plane unhealthy.
	DefaultFailures = 3
	// DefaultTstale is how long the active plane may stay silent before it
	// counts as stale.
	DefaultTstale = 90 * time.Second
	// DefaultTprobe is the interval between liveness probes.
	DefaultTprobe = 20 * time.Second
	// DefaultTdwell is the minimum stay on a plane before switching back to the
	// preferred one.
	DefaultTdwell = 30 * time.Second
	// DefaultTminGap is the minimum interval between any two switchovers.
	DefaultTminGap = 60 * time.Second
	// DefaultStopTimeout bounds Policy.Stop.
	DefaultStopTimeout = 5 * time.Second
	// DefaultQueueDepth bounds the inbound event channel.
	DefaultQueueDepth = 256
)

// StandbyMode selects how an inactive plane is kept and verified.
type StandbyMode uint8

// Standby modes.
const (
	// StandbyCold leaves the inactive plane idle: the group never starts it and
	// never writes to it, so it stays in STOPDT from the peer's point of view.
	// Its health is taken from the link state alone. This is the default.
	StandbyCold StandbyMode = iota
	// StandbyWarm keeps the inactive plane's link up and probes it with
	// Policy.Probe every Tprobe, so a half-open link is detected before it is
	// promoted. The caller must supply a link whose Start establishes the
	// connection but leaves data transfer stopped.
	StandbyWarm
)

// String returns the mode name.
func (m StandbyMode) String() string {
	switch m {
	case StandbyCold:
		return "cold"
	case StandbyWarm:
		return "warm"
	default:
		return "invalid"
	}
}

// Reason names why a switchover happened (F10.2 L1-L4).
type Reason uint8

// Switchover criteria. The zero value is the group's first activation, which is
// not a switchover.
const (
	// ReasonStartup is the first activation, before any failure.
	ReasonStartup Reason = iota
	// ReasonSendFailure is L1: t1 expiry or a send failure on the active plane.
	ReasonSendFailure
	// ReasonProbeFailures is L2: Failures consecutive probe failures.
	ReasonProbeFailures
	// ReasonStale is L3: the active plane was silent for longer than Tstale.
	ReasonStale
	// ReasonForced is L4: an operator forced the switch.
	ReasonForced
	// ReasonPreferred is a switch back to the higher-priority plane once Tdwell
	// has elapsed.
	ReasonPreferred
	// ReasonRecovery brings a group back up after both planes were down.
	ReasonRecovery
)

// String returns the criterion name used in transitions and errors.
func (r Reason) String() string {
	switch r {
	case ReasonStartup:
		return "startup"
	case ReasonSendFailure:
		return "L1 send failure"
	case ReasonProbeFailures:
		return "L2 probe failures"
	case ReasonStale:
		return "L3 stale active plane"
	case ReasonForced:
		return "L4 operator forced"
	case ReasonPreferred:
		return "priority switch-back"
	case ReasonRecovery:
		return "recovery"
	default:
		return "unknown"
	}
}

// Policy configures a group. Zero fields are replaced by the documented
// defaults, so a Policy{} is a working cold-standby configuration, and the
// result is validated at construction.
type Policy struct {
	// Mode selects cold (default) or warm standby handling.
	Mode StandbyMode
	// Failures is N, the consecutive failure count that triggers a switchover
	// (L1, L2) or marks a plane unhealthy. Default DefaultFailures.
	Failures int
	// Tstale is how long the active plane may be silent before it counts as
	// stale (L3). Silence is measured from the last frame the group received,
	// so set it above the longest expected silence. Zero means the default and
	// a negative value disables the check. Default DefaultTstale.
	Tstale time.Duration
	// Tprobe is the interval between liveness probes and between criterion
	// evaluations. Default DefaultTprobe.
	Tprobe time.Duration
	// Tdwell is the minimum stay on a plane before switching back to the
	// preferred one. Default DefaultTdwell.
	Tdwell time.Duration
	// TminGap is the minimum interval between any two switchovers.
	// Default DefaultTminGap.
	TminGap time.Duration
	// Probe returns the TESTFR-equivalent frame written to a warm plane.
	// Required by StandbyWarm, ignored by StandbyCold.
	Probe func() []byte
	// Initialise re-runs station initialisation on the newly active plane; it
	// is the D12 hook that keeps this package free of station imports. It is
	// called once per switchover, with the plane's own link.Conn, and must
	// return before user traffic resumes.
	Initialise func(ctx context.Context, l link.Conn) error
	// Stop stops a plane a switchover demoted: it sends STOPDT (104) or stops
	// polling (101), so the old session does not keep acknowledging into a
	// void. It is the same decoupling as Initialise and keeps this package free
	// of station imports. It is called once per demotion, with the demoted
	// plane's own link.Conn, after the new plane is active, on its own
	// goroutine and with a context bounded by StopTimeout, so it never holds up
	// the active plane. An error is recorded in Status.Err and is never fatal:
	// the switchover has already succeeded. Nil (the default) means the demoted
	// plane is left alone.
	Stop func(ctx context.Context, l link.Conn) error
	// StopTimeout bounds Policy.Stop, which is not user traffic and must not
	// keep a demoted plane, or Close, waiting. Default DefaultStopTimeout.
	StopTimeout time.Duration
	// OnTransition observes every state transition. It is called from the
	// group's goroutines and must not block.
	OnTransition func(Transition)
	// Clock drives probing and rate limiting. Default SystemClock().
	Clock Clock
	// QueueDepth bounds the inbound event channel. Default DefaultQueueDepth.
	QueueDepth int
}

// WithDefaults returns a copy of p with every zero field replaced by its
// default.
func (p Policy) WithDefaults() Policy {
	if p.Failures == 0 {
		p.Failures = DefaultFailures
	}
	if p.Tstale == 0 {
		p.Tstale = DefaultTstale
	}
	if p.Tprobe == 0 {
		p.Tprobe = DefaultTprobe
	}
	if p.Tdwell == 0 {
		p.Tdwell = DefaultTdwell
	}
	if p.TminGap == 0 {
		p.TminGap = DefaultTminGap
	}
	if p.StopTimeout == 0 {
		p.StopTimeout = DefaultStopTimeout
	}
	if p.Clock == nil {
		p.Clock = SystemClock()
	}
	if p.QueueDepth == 0 {
		p.QueueDepth = DefaultQueueDepth
	}
	return p
}

// Validate rejects a policy that cannot describe a working group. The failing
// field is named.
func (p Policy) Validate() error {
	if p.Failures < 1 {
		return fmt.Errorf("%w: Failures %d, want at least 1", ErrBadPolicy, p.Failures)
	}
	if p.Tprobe <= 0 {
		return fmt.Errorf("%w: Tprobe %s, want a positive interval", ErrBadPolicy, p.Tprobe)
	}
	if p.Tdwell < 0 {
		return fmt.Errorf("%w: Tdwell %s, want zero or more", ErrBadPolicy, p.Tdwell)
	}
	if p.TminGap < 0 {
		return fmt.Errorf("%w: TminGap %s, want zero or more", ErrBadPolicy, p.TminGap)
	}
	if p.StopTimeout < 0 {
		return fmt.Errorf("%w: StopTimeout %s, want zero or more", ErrBadPolicy, p.StopTimeout)
	}
	if p.QueueDepth < 1 {
		return fmt.Errorf("%w: QueueDepth %d, want a positive buffer", ErrBadPolicy, p.QueueDepth)
	}
	switch p.Mode {
	case StandbyCold:
	case StandbyWarm:
		if p.Probe == nil {
			return fmt.Errorf("%w: warm standby needs a Probe frame", ErrBadPolicy)
		}
	default:
		return fmt.Errorf("%w: standby mode %d", ErrBadPolicy, p.Mode)
	}
	return nil
}

// normalize applies the defaults and validates the result.
func (p Policy) normalize() (Policy, error) {
	p = p.WithDefaults()
	if err := p.Validate(); err != nil {
		return p, err
	}
	return p, nil
}
