// Command redundancy runs one master over two redundant IEC 60870-5-104
// planes: it initialises, interrogates, kills the active plane, reports the
// switchover and interrogates again on the standby. Everything runs in this
// process on loopback; no hardware and no external service.
//
//	go run ./examples/redundancy
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gythialy/go60870/apci"
	"github.com/gythialy/go60870/iec"
	"github.com/gythialy/go60870/link"
	"github.com/gythialy/go60870/redundancy"
	"github.com/gythialy/go60870/station"
)

const (
	// ca is the common address both outstations answer.
	ca uint16 = 1
	// probeInterval paces the group's criterion evaluation. The example runs on
	// the system clock and must finish in a couple of seconds.
	probeInterval = 50 * time.Millisecond
	// switchTimeout bounds the wait for the failover.
	switchTimeout = 5 * time.Second
)

var fields = iec.IEC104Fields()

func main() {
	if err := run(context.Background(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "redundancy:", err)
		os.Exit(1)
	}
}

// run drives the whole scenario and returns the first failure.
func run(parent context.Context, out io.Writer) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()

	// Steps 1 and 2: two outstations, each on its own port, and one master-side
	// session per plane.
	a, err := newPlane(ctx, "A", out)
	if err != nil {
		return err
	}
	defer func() { _ = a.close() }()
	b, err := newPlane(ctx, "B", out)
	if err != nil {
		return err
	}
	defer func() { _ = b.close() }()
	say(out, "step 1/6 planes listening: A on %s, B on %s\n", a.ln.Addr(), b.ln.Addr())

	// The group is the link.Conn the master sees: the station layer does not
	// know that there are two planes behind it.
	events := make(chan redundancy.Transition, 128)
	var runs atomic.Int64
	g, err := redundancy.New(a.conn, b.conn, redundancy.Policy{
		Tprobe:       probeInterval,
		Initialise:   func(ctx context.Context, l link.Conn) error { return reinit(ctx, l, &runs) },
		OnTransition: func(tr redundancy.Transition) { notify(events, tr) },
	})
	if err != nil {
		return fmt.Errorf("group: %w", err)
	}
	defer func() { _ = g.Close() }()

	values := &counter{}
	m, err := station.NewMaster(g, station.MasterOptions{
		CA:       ca,
		Fields:   fields,
		Protocol: station.Proto104,
		OnASDU:   values.onASDU,
	})
	if err != nil {
		return fmt.Errorf("master: %w", err)
	}
	defer func() { _ = m.Close() }()

	// Step 3: the group promotes plane A and runs the initialisation hook once.
	if err := m.Start(ctx); err != nil {
		return fmt.Errorf("initialise: %w", err)
	}
	st := g.Status()
	say(out, "step 2/6 group active on plane %s, generation %d, initialisations %d\n",
		st.Active, st.Gen, st.Initialisations)

	// Step 4: read the values through the active plane.
	seen := values.count()
	if err := m.Interrogate(ctx, station.QOIStation); err != nil {
		return fmt.Errorf("interrogation on plane A: %w", err)
	}
	if got := values.count() - seen; got == 0 {
		return errors.New("interrogation on plane A returned no values")
	}
	say(out, "step 3/6 interrogation answered on plane %s, %d single points\n", st.Active, values.count()-seen)

	// Step 5: the far end of the active plane dies. Everything the master does
	// next goes through the group, which has to notice and switch.
	before := runs.Load()
	a.kill()
	switched, err := waitSwitchover(ctx, events, out, st.Gen)
	if err != nil {
		return err
	}
	ran := runs.Load() - before
	say(out, "step 4/6 plane A died: switchover reason %q, now active on plane %s, generation %d\n",
		switched.Reason, switched.Plane, switched.Gen)
	if ran != 1 {
		return fmt.Errorf("re-initialisation ran %d times for one switchover, want once", ran)
	}
	say(out, "step 5/6 re-initialisation ran once on plane %s (%d since startup)\n",
		switched.Plane, runs.Load())

	// Step 6: the session is usable again, so the values can be re-read.
	seen = values.count()
	if err := m.Interrogate(ctx, station.QOIStation); err != nil {
		return fmt.Errorf("interrogation on plane B: %w", err)
	}
	if got := values.count(); got <= seen {
		return fmt.Errorf("interrogation after the switchover returned no new values, %d -> %d", seen, got)
	}
	say(out, "step 6/6 interrogation answered on plane %s, %d single points\n", switched.Plane, values.count()-seen)
	return nil
}

// say writes one progress line. A diagnostic writer that fails mid-run is not
// worth aborting the scenario for.
func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

// reinit is the group's D12 hook: it runs once on the newly active plane before
// user traffic resumes. The group keeps its outbound queue frozen and drops data
// frames while the hook runs, so the hook re-arms the session with a clock
// synchronisation and returns; re-reading the values is the master's job once
// the switchover has completed.
func reinit(ctx context.Context, l link.Conn, runs *atomic.Int64) error {
	a := &iec.ASDU{
		Type:    iec.CCSNA1,
		Cause:   iec.Cause{Reason: iec.COTActivation},
		CA:      ca,
		Objects: []iec.Object{&iec.ClockSync{IOA: 0, T: iec.CP56From(time.Now())}},
	}
	pdu, err := a.Encode(fields)
	if err != nil {
		return fmt.Errorf("encode clock sync: %w", err)
	}
	if err := l.Send(ctx, pdu, link.SendOptions{}); err != nil {
		return fmt.Errorf("send clock sync: %w", err)
	}
	runs.Add(1)
	return nil
}

// notify hands a transition to the example without ever blocking the group.
func notify(events chan<- redundancy.Transition, tr redundancy.Transition) {
	select {
	case events <- tr:
	default:
	}
}

// waitSwitchover waits for the group to finish moving to another plane and
// prints the transitions that explain it. Transitions of the activation the
// group already made are ignored: they are older than fromGen.
func waitSwitchover(ctx context.Context, events <-chan redundancy.Transition, out io.Writer, fromGen int64) (redundancy.Transition, error) {
	ctx, cancel := context.WithTimeout(ctx, switchTimeout)
	defer cancel()
	for {
		select {
		case tr, ok := <-events:
			if !ok {
				return redundancy.Transition{}, errors.New("transition stream closed before the switchover")
			}
			if tr.Gen < fromGen || tr.Reason == redundancy.ReasonStartup {
				continue
			}
			switch tr.Event {
			case redundancy.EventFailover, redundancy.EventPlanesDown, redundancy.EventInitFailed:
				say(out, "         %s: %s -> %s on plane %s (%s)\n", tr.Event, tr.From, tr.To, tr.Plane, tr.Reason)
			case redundancy.EventSwitched:
				return tr, nil
			case redundancy.EventStart, redundancy.EventPromote, redundancy.EventAborted,
				redundancy.EventSuppressed, redundancy.EventRecovered:
				// Not the failover this example waits for.
			}
		case <-ctx.Done():
			return redundancy.Transition{}, fmt.Errorf("waiting for the switchover: %w", ctx.Err())
		}
	}
}

// counter counts the single points the master decodes, which is the evidence
// that an interrogation was really answered.
type counter struct {
	mu     sync.Mutex
	points int
}

func (c *counter) onASDU(a *iec.ASDU) {
	if a.Type != iec.MSPNA1 {
		return
	}
	c.mu.Lock()
	c.points += len(a.Objects)
	c.mu.Unlock()
}

func (c *counter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.points
}

// plane is one side of the pair: a 104 outstation listening on loopback and the
// master-side session connected to it.
type plane struct {
	name  string
	ln    *apci.Listener
	conn  *apci.Conn
	peer  chan *apci.Conn
	ready chan struct{}
	once  sync.Once
}

// newPlane starts the outstation of one plane and connects to it.
func newPlane(ctx context.Context, name string, out io.Writer) (*plane, error) {
	p := &plane{name: name, peer: make(chan *apci.Conn, 1), ready: make(chan struct{})}
	ln, err := apci.Listen(ctx, "127.0.0.1:0", apci.Options{}, func(c *apci.Conn) {
		select {
		case p.peer <- c:
		default:
			_ = c.Close()
			return
		}
		go p.serve(ctx, c, out)
	})
	if err != nil {
		return nil, fmt.Errorf("plane %s listen: %w", name, err)
	}
	p.ln = ln
	conn, err := apci.Dial(ctx, ln.Addr().String(), apci.Options{})
	if err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("plane %s dial: %w", name, err)
	}
	p.conn = conn
	select {
	case <-p.ready:
	case <-ctx.Done():
		return nil, fmt.Errorf("plane %s did not become ready: %w", name, ctx.Err())
	}
	return p, nil
}

// serve runs the controlled station of one plane until ctx is cancelled.
func (p *plane) serve(ctx context.Context, c *apci.Conn, out io.Writer) {
	defer func() { _ = c.Close() }()
	defer p.signal()

	o, err := station.NewOutstation(c, station.OutstationOptions{CA: ca, Fields: fields})
	if err != nil {
		say(out, "plane %s outstation: %v\n", p.name, err)
		return
	}
	s := o.Store()
	_ = s.Add(station.Point{IOA: 1, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 1, Val: true}, Group: 1})
	_ = s.Add(station.Point{IOA: 4001, Kind: station.KindNormalized, Value: &iec.Normalized{IOA: 4001, Val: 1234}, Group: 9})
	_ = s.Add(station.Point{IOA: 6001, Kind: station.KindSingle, Value: &iec.SinglePoint{IOA: 6001, Val: false}, Group: 1})

	if err := o.Start(ctx); err != nil {
		say(out, "plane %s outstation start: %v\n", p.name, err)
		return
	}
	p.signal()
	<-ctx.Done()
	_ = o.Close()
}

// signal reports the plane as ready, once.
func (p *plane) signal() { p.once.Do(func() { close(p.ready) }) }

// kill closes the far end of the plane: the accepted outstation session and its
// listener, which is what a dead remote device looks like.
func (p *plane) kill() {
	select {
	case c := <-p.peer:
		_ = c.Close()
	default:
	}
	_ = p.ln.Close()
}

// close releases the master-side session and the listener.
func (p *plane) close() error {
	_ = p.ln.Close()
	return p.conn.Close()
}
