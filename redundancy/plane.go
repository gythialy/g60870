package redundancy

import "github.com/gythialy/go60870/link"

// Plane is one side of a redundant pair.
type Plane struct {
	// Name identifies the plane in events and errors. New names the planes "A"
	// and "B"; an empty Name is filled in the same way.
	Name string
	// Conn is the link carrying the plane.
	Conn link.Conn
	// Priority orders the planes: the lowest value is preferred and is the one
	// activated first and switched back to. Equal priorities keep the argument
	// order.
	Priority int
}

// plane is the runtime view of one configured plane. Its fields are guarded by
// Group.mu; no link.Conn method is ever called while that lock is held.
type plane struct {
	Plane
	index   int   // position in the group's priority order
	gen     int64 // generation this plane last became active under
	up      bool  // the link is established
	broken  bool  // the last start or link event failed
	stopped bool  // the link was stopped after the plane was demoted
	fails   int   // consecutive failure signals
}
