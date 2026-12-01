package station

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/gythialy/go60870/iec"
)

// Telecontrol errors. Each one is reported to the master as a negative
// activation confirmation.
var (
	// ErrNotControllable reports a command aimed at a point that is not
	// controllable.
	ErrNotControllable = errors.New("station: point is not controllable")
	// ErrUnknownPoint reports a command aimed at an address the table does not
	// hold.
	ErrUnknownPoint = errors.New("station: command target is not in the point table")
	// ErrNoSelection reports an execute without a preceding select.
	ErrNoSelection = errors.New("station: execute without a selection")
	// ErrSelectionBusy reports a select while another selection is outstanding.
	ErrSelectionBusy = errors.New("station: another selection is outstanding")
	// ErrSelectTimeout reports an execute after the selection expired.
	ErrSelectTimeout = errors.New("station: selection timed out")
	// ErrCommandMismatch reports an execute that does not match the selection.
	ErrCommandMismatch = errors.New("station: execute does not match the selection")
	// ErrBadCommand reports a control ASDU that does not carry exactly one
	// information object.
	ErrBadCommand = errors.New("station: control ASDU must carry one information object")
)

// DefaultSelectTimeout is used when CommandOptions.SelectTimeout is zero.
const DefaultSelectTimeout = 30 * time.Second

// CommandMode selects the telecontrol sequence.
type CommandMode uint8

// Telecontrol modes.
const (
	// SelectBeforeOperate runs select, execute and termination.
	SelectBeforeOperate CommandMode = iota
	// DirectExecute runs the execute step only. A select request is confirmed
	// but stores no selection, because the following execute does not need one.
	DirectExecute
)

// CommandState is the position of the telecontrol state machine.
type CommandState uint8

// Telecontrol states.
const (
	// CmdIdle waits for a select or a direct execute.
	CmdIdle CommandState = iota
	// CmdSelected holds a selection until it executes or expires.
	CmdSelected
	// CmdExecuted is transient: it is left as ACTTERM is emitted.
	CmdExecuted
)

// String returns the state name.
func (s CommandState) String() string {
	switch s {
	case CmdIdle:
		return "idle"
	case CmdSelected:
		return "selected"
	case CmdExecuted:
		return "executed"
	default:
		return "invalid"
	}
}

// CommandOptions configures the telecontrol handler.
type CommandOptions struct {
	// Mode selects select-before-operate or direct execute.
	Mode CommandMode
	// SelectTimeout bounds the time between select and execute.
	SelectTimeout time.Duration
	// Now is the clock used for deadlines. Defaults to time.Now.
	Now func() time.Time
	// Controllable reports whether a point accepts commands. Nil accepts
	// every point in the table.
	Controllable func(ioa uint32) bool
}

func (o CommandOptions) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o CommandOptions) timeout() time.Duration {
	if o.SelectTimeout <= 0 {
		return DefaultSelectTimeout
	}
	return o.SelectTimeout
}

// selection is the state remembered between select and execute.
type selection struct {
	ioa      uint32
	key      cmdKey
	deadline time.Time
}

// Controller runs the telecontrol state machine. It owns no goroutine and
// serialises through a mutex, so callers may share one controller.
type Controller struct {
	mu     sync.Mutex
	opts   CommandOptions
	get    func(uint32) (Point, bool)
	state  CommandState
	sel    selection
	faults uint64
}

// NewController returns a controller that validates commands against get.
func NewController(o CommandOptions, get func(uint32) (Point, bool)) *Controller {
	return &Controller{opts: o, get: get}
}

// State reports the current state of the state machine.
func (c *Controller) State() CommandState {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()
	return c.state
}

// Selection reports the selected address, if any.
func (c *Controller) Selection() (uint32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()
	if c.state != CmdSelected {
		return 0, false
	}
	return c.sel.ioa, true
}

// Faults reports how many commands were answered negatively.
func (c *Controller) Faults() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.faults
}

// Handle evaluates one control ASDU. Frames are the confirmations in send
// order; Applied is non-nil only when the device model must adopt a new value,
// which is what keeps a rejected command from touching the point.
func (c *Controller) Handle(a *iec.ASDU) (frames []Frame, applied *Point, fault error) {
	if len(a.Objects) != 1 {
		return c.reject(a, ErrBadCommand)
	}
	obj := a.Objects[0]
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expireLocked()

	if c.opts.Controllable != nil && !c.opts.Controllable(obj.Addr()) {
		return c.rejectLocked(a, ErrNotControllable)
	}
	point, ok := c.get(obj.Addr())
	if !ok {
		return c.rejectLocked(a, ErrUnknownPoint)
	}
	key, kind, err := commandKey(obj)
	if err != nil {
		return c.rejectLocked(a, err)
	}
	if kind != point.Kind {
		return c.rejectLocked(a, fmt.Errorf("%w: point %d is %s", ErrKindMismatch, point.IOA, point.Kind))
	}
	if c.opts.Mode == DirectExecute || !isSelect(obj) {
		return c.executeLocked(a, obj, key, point)
	}
	return c.selectLocked(a, obj, key)
}

// selectLocked records a selection and confirms it. A second select is refused
// but keeps the outstanding selection, so a lost confirmation does not break
// the sequence.
func (c *Controller) selectLocked(a *iec.ASDU, obj iec.Object, key cmdKey) ([]Frame, *Point, error) {
	if c.state == CmdSelected {
		c.faults++
		return []Frame{{ASDU: confirmASDU(a.CA, a.Type, obj, iec.COTActivationConfirm, true),
			Prio: PrioCommand}}, nil, ErrSelectionBusy
	}
	c.sel = selection{ioa: obj.Addr(), key: key, deadline: c.opts.now().Add(c.opts.timeout())}
	c.state = CmdSelected
	return c.confirmFrames(a, obj), nil, nil
}

// executeLocked validates the execute against the selection and applies it.
func (c *Controller) executeLocked(a *iec.ASDU, obj iec.Object, key cmdKey, point Point) ([]Frame, *Point, error) {
	if c.opts.Mode != DirectExecute {
		if c.state != CmdSelected {
			return c.rejectLocked(a, ErrNoSelection)
		}
		if c.sel.ioa != obj.Addr() || c.sel.key != key {
			return c.rejectLocked(a, ErrCommandMismatch)
		}
	}
	c.state = CmdExecuted
	applied := &Point{
		IOA:   point.IOA,
		Kind:  point.Kind,
		Value: commandValue(obj),
		Group: point.Group,
		TS:    c.opts.now(),
	}
	frames := append(c.confirmFrames(a, obj),
		Frame{ASDU: confirmASDU(a.CA, a.Type, obj, iec.COTActivationTerminated, false),
			Prio: PrioCommand})
	c.state = CmdIdle
	c.sel = selection{}
	return frames, applied, nil
}

// reject answers one command negatively and returns to idle.
func (c *Controller) reject(a *iec.ASDU, err error) ([]Frame, *Point, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rejectLocked(a, err)
}

// rejectLocked is reject under the already held lock.
func (c *Controller) rejectLocked(a *iec.ASDU, err error) ([]Frame, *Point, error) {
	c.faults++
	c.state = CmdIdle
	c.sel = selection{}
	var obj iec.Object // a malformed request has nothing to echo
	if len(a.Objects) == 1 {
		obj = a.Objects[0]
	}
	return []Frame{{ASDU: confirmASDU(a.CA, a.Type, obj, iec.COTActivationConfirm, true),
		Prio: PrioCommand}}, nil, err
}

// confirmFrames builds the positive activation confirmation of one command.
func (c *Controller) confirmFrames(a *iec.ASDU, obj iec.Object) []Frame {
	return []Frame{{ASDU: confirmASDU(a.CA, a.Type, obj, iec.COTActivationConfirm, false),
		Prio: PrioCommand}}
}

// expireLocked drops a selection whose deadline has passed.
func (c *Controller) expireLocked() {
	if c.state != CmdSelected {
		return
	}
	if c.opts.now().After(c.sel.deadline) {
		c.state = CmdIdle
		c.sel = selection{}
	}
}

// isSelect reports whether a command carries the select qualifier.
func isSelect(obj iec.Object) bool {
	switch x := obj.(type) {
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

// cmdKey is the comparable content of a command, which is what an execute must
// match: address, value and qualifier, but never the select bit.
type cmdKey struct {
	ioa  uint32
	bits uint32 // unsigned command value
	snum int32  // signed command value
	qual uint8
	kind iec.ValueKind
}

// commandKey extracts the command key and the point kind the command targets.
func commandKey(obj iec.Object) (cmdKey, ValueKind, error) {
	switch x := obj.(type) {
	case *iec.SingleCommand:
		k := cmdKey{ioa: x.IOA, bits: uint32(boolBit(x.On)), qual: x.Qual.Qual}
		return k, KindSingle, nil
	case *iec.DoubleCommand:
		k := cmdKey{ioa: x.IOA, bits: uint32(x.State & 0x03), qual: x.Qual.Qual}
		return k, KindDouble, nil
	case *iec.RegulatingStep:
		k := cmdKey{ioa: x.IOA, bits: uint32(x.Step & 0x03), qual: x.Qual.Qual}
		return k, KindStep, nil
	case *iec.Setpoint:
		k, kind, err := setpointKey(x)
		return k, kind, err
	case *iec.BitstringCommand:
		k := cmdKey{ioa: x.IOA, bits: x.Val}
		return k, KindBits, nil
	default:
		return cmdKey{}, 0, fmt.Errorf("%w: %T", ErrBadCommand, obj)
	}
}

// setpointKey extracts the key of a setpoint command and the point kind it
// targets.
func setpointKey(x *iec.Setpoint) (cmdKey, ValueKind, error) {
	k := cmdKey{ioa: x.IOA, qual: x.Qual.Qual, kind: x.Kind}
	kind := KindNormalized
	switch x.Kind {
	case iec.KindNormalized:
		k.snum = int32(x.N)
	case iec.KindScaled:
		k.snum = int32(x.S)
		kind = KindScaled
	case iec.KindFloat:
		k.bits = math.Float32bits(x.F)
		kind = KindFloat
	default:
		return cmdKey{}, 0, fmt.Errorf("%w: setpoint kind %d", ErrBadCommand, x.Kind)
	}
	return k, kind, nil
}

// commandValue turns a command into the monitor value the device model adopts.
func commandValue(obj iec.Object) any {
	switch x := obj.(type) {
	case *iec.SingleCommand:
		return &iec.SinglePoint{IOA: x.IOA, Val: x.On}
	case *iec.DoubleCommand:
		return &iec.DoublePoint{IOA: x.IOA, Val: x.State & 0x03}
	case *iec.RegulatingStep:
		return &iec.StepPosition{IOA: x.IOA, Val: int8(x.Step & 0x03)}
	case *iec.Setpoint:
		return setpointValue(x)
	case *iec.BitstringCommand:
		return &iec.Bitstring32{IOA: x.IOA, Val: x.Val}
	default:
		return nil
	}
}

// setpointValue converts a setpoint command to its measured value.
func setpointValue(x *iec.Setpoint) any {
	switch x.Kind {
	case iec.KindNormalized:
		return &iec.Normalized{IOA: x.IOA, Val: x.N}
	case iec.KindScaled:
		return &iec.Scaled{IOA: x.IOA, Val: x.S}
	default:
		return &iec.Float{IOA: x.IOA, Val: x.F}
	}
}
