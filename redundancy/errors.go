package redundancy

import "errors"

// Errors returned by the group.
var (
	// ErrNoPlane reports a plane configured without a link.Conn.
	ErrNoPlane = errors.New("redundancy: a plane needs a link.Conn")
	// ErrSameLink reports both planes sharing one link.Conn.
	ErrSameLink = errors.New("redundancy: both planes use the same link.Conn")
	// ErrBadPolicy reports a policy that cannot describe a working group.
	ErrBadPolicy = errors.New("redundancy: invalid policy")
	// ErrAllPlanesDown reports that neither plane is usable: traffic fails with
	// this error until a probe finds a plane again.
	ErrAllPlanesDown = errors.New("redundancy: both planes are down")
	// ErrNoHealthyPlane reports a switchover with no plane to switch to.
	ErrNoHealthyPlane = errors.New("redundancy: no healthy standby plane")
	// ErrRateLimited reports a switchover denied by Tdwell or TminGap.
	ErrRateLimited = errors.New("redundancy: switchover rate limited")
	// ErrStaleGeneration reports work accepted on a plane that was demoted
	// before it completed: the acknowledgement is discarded, not applied.
	ErrStaleGeneration = errors.New("redundancy: stale plane generation")
	// ErrPlaneDown reports a plane that failed its liveness probe or its start.
	ErrPlaneDown = errors.New("redundancy: plane is down")
	// ErrInitFailed reports a failed initialisation hook after a switchover.
	ErrInitFailed = errors.New("redundancy: initialisation after switchover failed")
	// ErrStopFailed reports a failed Policy.Stop on a demoted plane. The
	// switchover already succeeded and the group stays active.
	ErrStopFailed = errors.New("redundancy: stopping the demoted plane failed")
)
