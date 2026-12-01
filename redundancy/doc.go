// Package redundancy presents two link.Conn planes as one link.Conn (D8): the
// station layer is identical with and without redundancy.
//
// # Invariants
//
// The following hold at every instant, and are asserted in tests rather than
// only documented:
//
//  1. At most one plane is active, and only the active plane may send user data
//     or run initialisation.
//  2. A Send never overlaps a Send on the other plane: the outbound gate admits
//     one dispatch at a time.
//  3. Frames and acknowledgements from a plane that was demoted are dropped by
//     generation, never applied to the new plane's session.
//  4. A switchover is rate limited (Tdwell for a switch-back, TminGap between
//     any two switchovers) and the soft criteria require N consecutive
//     failures.
//
// # Phases
//
//	PhaseCold / PhaseWarm ──▶ PhaseProbing ──▶ PhaseSwitchover ──▶ PhaseActive
//	       ▲                                            │
//	       └────────────── PhaseDown ◀──────────────────┘
//
// Every edge is reported as a named Event through Policy.OnTransition:
// EventStart, EventPromote, EventFailover, EventSwitched, EventAborted,
// EventSuppressed, EventPlanesDown, EventInitFailed, EventRecovered and
// EventStopFailed.
//
// # Switch criteria
//
//	L1 ReasonSendFailure   a Send on the active plane failed (t1 expiry, reset)
//	L2 ReasonProbeFailures N consecutive probe failures on the active plane
//	L3 ReasonStale         the active plane has been silent for longer than Tstale
//	L4 ReasonForced        an operator called Force
//
// L1 and L2 need Policy.Failures consecutive signals; L3 is time-qualified by
// Tstale and therefore switches on the first sample; L4 is explicit.
//
// # Switchover order
//
// Group.switchTo enforces this order and documents it where it is implemented:
//
//  1. freeze the outbound queue;
//  2. drain the dispatch in flight (the snapshot of outstanding work);
//  3. swap planes and bump the generation;
//  4. re-run Policy.Initialise exactly once on the new plane;
//  5. resume the queue and stop the demoted plane with Policy.Stop, bounded by
//     Policy.StopTimeout and off the active plane's path.
//
// # Standby handling
//
// A cold standby (the default) is never written to and never started: it stays
// in STOPDT from the peer's point of view and is brought up only when promoted.
// A warm standby is started at the link level and probed with
// Policy.Probe every Tprobe, so a half-open link is detected before it is
// promoted. Probing a warm plane requires a link whose Start establishes the
// connection but leaves data transfer stopped; the group itself never sends
// user data on a standby.
//
// # Deliberately out of scope
//
// The group does not encode protocol frames: probing and STOPDT are expressed
// as opaque PDUs supplied by the caller (Policy.Probe, Policy.Stop) so that the
// package depends on link alone. It does not close a demoted plane either — the
// link's own supervision (and Group.Close) owns that.
package redundancy
