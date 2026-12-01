package redundancy

import "time"

// Phase is the redundancy state machine state. It is deliberately not
// link.State: the group maps it onto link.State in Group.State.
type Phase uint8

// Phases.
const (
	// PhaseCold is the initial state of a cold-standby group: no plane is
	// active and no standby is probed.
	PhaseCold Phase = iota
	// PhaseWarm is the initial state of a warm-standby group: no plane is
	// active and standbys are probed.
	PhaseWarm
	// PhaseProbing looks for a plane good enough to activate.
	PhaseProbing
	// PhaseSwitchover is a switch in progress: the outbound queue is frozen,
	// the generation is bumped and the initialisation hook runs.
	PhaseSwitchover
	// PhaseActive has one plane active and initialised; it owns Send.
	PhaseActive
	// PhaseDown has no usable plane. Traffic fails with ErrAllPlanesDown until
	// a probe finds a plane again.
	PhaseDown
)

// String returns the phase name.
func (p Phase) String() string {
	switch p {
	case PhaseCold:
		return "cold"
	case PhaseWarm:
		return "warm"
	case PhaseProbing:
		return "probing"
	case PhaseSwitchover:
		return "switchover"
	case PhaseActive:
		return "active"
	case PhaseDown:
		return "down"
	default:
		return "invalid"
	}
}

// Event names a state transition. Every transition the group makes is reported
// with one of these.
type Event uint8

// Transition events.
const (
	// EventStart leaves Cold or Warm for Probing.
	EventStart Event = iota
	// EventPromote enters Switchover with no plane demoted: the first
	// activation or a recovery.
	EventPromote
	// EventFailover enters Switchover because a switch criterion fired.
	EventFailover
	// EventSwitched leaves Switchover for Active.
	EventSwitched
	// EventAborted leaves Switchover for Active with the previous plane still
	// in charge because the promotion could not be completed.
	EventAborted
	// EventSuppressed is a switchover denied by Tdwell or TminGap; the phase
	// does not change.
	EventSuppressed
	// EventPlanesDown enters Down because no plane is usable.
	EventPlanesDown
	// EventInitFailed enters Down because the initialisation hook failed.
	EventInitFailed
	// EventRecovered leaves Down for Probing because a plane answered again.
	EventRecovered
	// EventStopFailed reports a failed Policy.Stop on the plane a switchover
	// demoted. The phase does not change: the switchover already succeeded.
	EventStopFailed
)

// String returns the event name.
func (e Event) String() string {
	switch e {
	case EventStart:
		return "start"
	case EventPromote:
		return "promote"
	case EventFailover:
		return "failover"
	case EventSwitched:
		return "switched"
	case EventAborted:
		return "aborted"
	case EventSuppressed:
		return "suppressed"
	case EventPlanesDown:
		return "planes-down"
	case EventInitFailed:
		return "init-failed"
	case EventRecovered:
		return "recovered"
	case EventStopFailed:
		return "stop-failed"
	default:
		return "invalid"
	}
}

// Transition is one named state change, published through Policy.OnTransition.
type Transition struct {
	From   Phase     // phase left; equal to To for EventSuppressed
	To     Phase     // phase entered
	Event  Event     // named edge
	Reason Reason    // switch criterion, ReasonStartup before any fault
	Plane  string    // plane the transition concerns, "" when none
	Gen    int64     // generation after the transition
	At     time.Time // when it happened, from the group's Clock
}

// Status is a snapshot of the group.
type Status struct {
	Phase           Phase     // current phase
	Active          string    // active plane name, "" when none
	Gen             int64     // generation counter, bumped by every switchover
	Reason          Reason    // reason of the last switchover or shutdown
	Err             error     // last fault or refused switchover, nil while healthy
	Switches        int       // completed switchovers, excluding the first activation
	Suppressed      int       // switchovers denied by Tdwell or TminGap
	Initialisations int       // Initialise hook invocations
	StaleDropped    uint64    // frames dropped because their plane was demoted
	LastSwitch      time.Time // when the last switchover completed
}
