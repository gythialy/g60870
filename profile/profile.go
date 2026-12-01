// Package profile holds the protocol parameter sets and their validation. It is
// the only place a timeout, window size or field width may be written down:
// every other package takes these values as configuration.
package profile

import (
	"errors"
	"fmt"
	"time"

	"github.com/gythialy/g60870/iec"
)

// Mode selects the IEC 60870-5-101 link procedure.
type Mode uint8

// Link procedures.
const (
	Unbalanced Mode = iota
	Balanced
)

func (m Mode) String() string {
	if m == Balanced {
		return "balanced"
	}
	return "unbalanced"
}

// Profile is one parameter set. It is a value: copy it, override one field,
// pass it around.
type Profile struct {
	Name string

	COTLen int
	CALen  int
	IOALen int

	T0 time.Duration
	T1 time.Duration
	T2 time.Duration
	T3 time.Duration

	K int
	W int

	Port int

	// 101 specifics.
	// LinkAddrLen is the link address width in octets: one, the standard's
	// default, or two for the regional configurations that use a wide address.
	// Zero means one.
	LinkAddrLen int
	Mode        Mode
	MaxRetries  int

	// RequireCAHighZero rejects common addresses above 255 on profiles whose
	// CA field is two octets but the guideline fixes the high byte to zero.
	RequireCAHighZero bool
}

// IEC104 is the standard IEC 60870-5-104 default parameter set.
var IEC104 = Profile{
	Name:       "IEC 60870-5-104",
	COTLen:     2,
	CALen:      2,
	IOALen:     3,
	T0:         30 * time.Second,
	T1:         15 * time.Second,
	T2:         10 * time.Second,
	T3:         20 * time.Second,
	K:          12,
	W:          8,
	Port:       2404,
	MaxRetries: 0,
}

// DL5104 is the CSG 104 guideline: the standard values plus a zero CA high byte.
var DL5104 = func() Profile {
	p := IEC104
	p.Name = "DL/T 634.5104 (CSG)"
	p.RequireCAHighZero = true
	return p
}()

// IEC101 is the standard IEC 60870-5-101 default parameter set.
var IEC101 = Profile{
	Name:        "IEC 60870-5-101",
	COTLen:      2,
	CALen:       2,
	IOALen:      3,
	T1:          15 * time.Second,
	T2:          10 * time.Second,
	T3:          20 * time.Second,
	LinkAddrLen: 1,
	Mode:        Unbalanced,
	MaxRetries:  6,
}

// DL5101 is the CSG 101 guideline: one-octet link address, COT, CA; two-octet
// IOA; unbalanced; six attempts before degrading.
var DL5101 = func() Profile {
	p := IEC101
	p.Name = "DL/T 634.5101 (CSG)"
	p.COTLen = 1
	p.CALen = 1
	p.IOALen = 2
	p.LinkAddrLen = 1
	p.MaxRetries = 6
	return p
}()

// ErrInvalid reports a profile that cannot be used.
var ErrInvalid = errors.New("profile: invalid")

// Option mutates a copy of a profile.
type Option func(*Profile)

// With applies options and returns a copy.
func (p Profile) With(opts ...Option) Profile {
	for _, o := range opts {
		o(&p)
	}
	return p
}

// Fields returns the ASDU header widths as the codec expects them.
func (p Profile) Fields() iec.FieldLengths {
	return iec.FieldLengths{COT: p.COTLen, CA: p.CALen, IOA: p.IOALen}
}

// Validate rejects values that cannot work together.
func (p Profile) Validate() error {
	if p.COTLen != 1 && p.COTLen != 2 {
		return fmt.Errorf("%w: COTLen=%d", ErrInvalid, p.COTLen)
	}
	if p.CALen != 1 && p.CALen != 2 {
		return fmt.Errorf("%w: CALen=%d", ErrInvalid, p.CALen)
	}
	if p.IOALen < 1 || p.IOALen > 3 {
		return fmt.Errorf("%w: IOALen=%d", ErrInvalid, p.IOALen)
	}
	// Windows only apply to 104; 101 leaves them zero and relies on a
	// window of one at the link layer.
	if p.K != 0 || p.W != 0 {
		if p.K < 1 || p.K > 32767 {
			return fmt.Errorf("%w: K=%d", ErrInvalid, p.K)
		}
		if p.W < 1 || p.W > p.K {
			return fmt.Errorf("%w: W=%d must be 1..K(%d)", ErrInvalid, p.W, p.K)
		}
	}
	if p.T1 < time.Second || p.T1 > 255*time.Second {
		return fmt.Errorf("%w: T1=%s", ErrInvalid, p.T1)
	}
	if p.T2 > 0 && p.T2 >= p.T1 {
		return fmt.Errorf("%w: T2=%s must be below T1=%s", ErrInvalid, p.T2, p.T1)
	}
	if p.T3 > 0 && p.T3 < p.T1 {
		return fmt.Errorf("%w: T3=%s must be at least T1=%s", ErrInvalid, p.T3, p.T1)
	}
	if p.LinkAddrLen < 0 || p.LinkAddrLen > 2 {
		return fmt.Errorf("%w: LinkAddrLen=%d", ErrInvalid, p.LinkAddrLen)
	}
	if p.Port < 0 || p.Port > 65535 {
		return fmt.Errorf("%w: Port=%d", ErrInvalid, p.Port)
	}
	return nil
}

// MustValidate panics if p is invalid. It is a convenience for construction
// sites that cannot return an error.
func (p Profile) MustValidate() {
	if err := p.Validate(); err != nil {
		panic(err)
	}
}

// MustValidate validates p and panics on failure.
func MustValidate(p Profile) { p.MustValidate() }

// WithT1 overrides t1.
func WithT1(d time.Duration) Option { return func(p *Profile) { p.T1 = d } }

// WithT2 overrides t2.
func WithT2(d time.Duration) Option { return func(p *Profile) { p.T2 = d } }

// WithT3 overrides t3.
func WithT3(d time.Duration) Option { return func(p *Profile) { p.T3 = d } }

// WithWindows overrides k and w.
func WithWindows(k, w int) Option {
	return func(p *Profile) { p.K, p.W = k, w }
}

// WithMode selects the 101 link procedure.
func WithMode(m Mode) Option { return func(p *Profile) { p.Mode = m } }

// WithFields overrides the ASDU header widths.
func WithFields(cot, ca, ioa int) Option {
	return func(p *Profile) { p.COTLen, p.CALen, p.IOALen = cot, ca, ioa }
}
