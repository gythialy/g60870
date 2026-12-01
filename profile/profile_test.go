package profile

import (
	"errors"
	"testing"
	"time"
)

func TestPresetsMatchTheGuidelines(t *testing.T) {
	cases := []struct {
		name string
		p    Profile
		cot  int
		ca   int
		ioa  int
		k    int
		w    int
	}{
		{"IEC104", IEC104, 2, 2, 3, 12, 8},
		{"DL5104", DL5104, 2, 2, 3, 12, 8},
		{"IEC101", IEC101, 2, 2, 3, 0, 0},
		{"DL5101", DL5101, 1, 1, 2, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.p.COTLen != c.cot || c.p.CALen != c.ca || c.p.IOALen != c.ioa {
				t.Fatalf("fields = %d/%d/%d, want %d/%d/%d", c.p.COTLen, c.p.CALen, c.p.IOALen, c.cot, c.ca, c.ioa)
			}
			if c.p.K != c.k || c.p.W != c.w {
				t.Fatalf("windows = %d/%d, want %d/%d", c.p.K, c.p.W, c.k, c.w)
			}
		})
	}
	if DL5104.T0 != 30*time.Second || DL5104.T1 != 15*time.Second ||
		DL5104.T2 != 10*time.Second || DL5104.T3 != 20*time.Second {
		t.Fatalf("DL5104 timers = %s/%s/%s/%s", DL5104.T0, DL5104.T1, DL5104.T2, DL5104.T3)
	}
	if IEC104.Port != 2404 || DL5104.Port != 2404 {
		t.Fatal("104 port must be 2404")
	}
	if DL5101.Mode != Unbalanced || DL5101.LinkAddrLen != 1 || DL5101.MaxRetries != 6 {
		t.Fatal("DL5101 must be unbalanced, one-octet address, six retries")
	}
}

func TestWithKeepsTheRest(t *testing.T) {
	p := DL5101.With(WithT1(5 * time.Second))
	if p.T1 != 5*time.Second {
		t.Fatalf("T1 = %s", p.T1)
	}
	if p.COTLen != 1 || p.IOALen != 2 || p.Mode != Unbalanced {
		t.Fatal("With must not touch other fields")
	}
	if DL5101.T1 == 5*time.Second {
		t.Fatal("With must not mutate the preset")
	}
}

func TestValidateRejects(t *testing.T) {
	base := IEC104
	cases := []struct {
		name string
		p    Profile
	}{
		{"COT length", base.With(WithFields(3, 2, 3))},
		{"CA length", base.With(WithFields(2, 3, 3))},
		{"IOA length", base.With(WithFields(2, 2, 4))},
		{"t2 not below t1", base.With(WithT1(10*time.Second), WithT2(10*time.Second))},
		{"t3 below t1", base.With(WithT1(30*time.Second), WithT3(20*time.Second))},
		{"w above k", base.With(WithWindows(4, 8))},
		{"w without k", base.With(WithWindows(0, 4))},
		{"k without w", base.With(WithWindows(4, 0))},
		{"link address length", base.With(func(p *Profile) { p.LinkAddrLen = 3 })},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.p.Validate(); !errors.Is(err, ErrInvalid) {
				t.Fatalf("want ErrInvalid, got %v", err)
			}
		})
	}
	for _, p := range []Profile{IEC104, DL5104, IEC101, DL5101} {
		if err := p.Validate(); err != nil {
			t.Fatalf("%s: %v", p.Name, err)
		}
	}
}

func TestFieldsMapToCodec(t *testing.T) {
	f := DL5101.Fields()
	if f.COT != 1 || f.CA != 1 || f.IOA != 2 {
		t.Fatalf("fields = %+v", f)
	}
	if !f.Valid() {
		t.Fatal("DL5101 fields must be valid")
	}
}

func TestMustValidateAndWithMode(t *testing.T) {
	// MustValidate must not panic for a valid profile.
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("unexpected panic: %v", r)
			}
		}()
		IEC104.MustValidate()
		MustValidate(IEC104)
	}()
	// WithMode coverage.
	p := IEC101.With(WithMode(Balanced))
	if p.Mode != Balanced {
		t.Fatalf("Mode = %v", p.Mode)
	}
	// String coverage.
}
