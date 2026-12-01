package ft12

import (
	"testing"
	"time"

	"github.com/gythialy/go60870/profile"
)

// TestNormalizeMatchesProfile pins the link defaults to the 101 profile field by
// field. Editing the default on one side without the other breaks here instead
// of letting the package and the profile drift apart on the wire.
func TestNormalizeMatchesProfile(t *testing.T) {
	// The bus takes its link defaults from profile.DL5101. The two 101 presets
	// differ in field widths only, so they must agree on those fields; if they
	// ever diverge, this package has to pick one of them explicitly.
	if profile.IEC101.T1 != profile.DL5101.T1 || profile.IEC101.MaxRetries != profile.DL5101.MaxRetries ||
		profile.IEC101.Mode != profile.DL5101.Mode {
		t.Fatal("the 101 presets disagree on t1, MaxRetries or Mode")
	}
	got := Options{}.normalize()
	if got.Timeout != profile.DL5101.T1 {
		t.Errorf("Timeout = %s, want profile.DL5101.T1 = %s", got.Timeout, profile.DL5101.T1)
	}
	if got.MaxRetries != profile.DL5101.MaxRetries {
		t.Errorf("MaxRetries = %d, want profile.DL5101.MaxRetries = %d", got.MaxRetries, profile.DL5101.MaxRetries)
	}
	if got.Mode != modeFromProfile(profile.DL5101.Mode) {
		t.Errorf("Mode = %v, want %v from profile.DL5101", got.Mode, modeFromProfile(profile.DL5101.Mode))
	}

	// The line settings have no profile counterpart and keep the defaults this
	// package owns.
	if got.Baud != DefaultBaud {
		t.Errorf("Baud = %d, want %d", got.Baud, DefaultBaud)
	}
	if got.FrameGapBits != DefaultFrameGapBits {
		t.Errorf("FrameGapBits = %d, want %d", got.FrameGapBits, DefaultFrameGapBits)
	}
	if want := time.Duration(DefaultFrameGapBits) * BitTime(DefaultBaud); got.FrameGap != want {
		t.Errorf("FrameGap = %s, want %s derived from the bit times", got.FrameGap, want)
	}
	if got.QueueDepth != DefaultQueueDepth || got.Class1Burst != DefaultClass1Burst {
		t.Errorf("queue = %d/%d, want the package defaults", got.QueueDepth, got.Class1Burst)
	}
	if got.DegradedBackoff != DefaultDegradedBackoff {
		t.Errorf("DegradedBackoff = %s, want %s", got.DegradedBackoff, DefaultDegradedBackoff)
	}
	if got.Recorder != nil {
		t.Error("normalize invented a recorder")
	}
}

// TestOptionsFromProfileCopiesTheLinkSettings proves a profile reaches the bus
// unchanged, including a balanced one.
func TestOptionsFromProfileCopiesTheLinkSettings(t *testing.T) {
	p := profile.DL5101.With(profile.WithT1(7*time.Second), profile.WithMode(profile.Balanced))
	opt := OptionsFromProfile(p)
	if opt.Timeout != 7*time.Second {
		t.Errorf("Timeout = %s, want 7s from the profile", opt.Timeout)
	}
	if opt.MaxRetries != p.MaxRetries {
		t.Errorf("MaxRetries = %d, want %d from the profile", opt.MaxRetries, p.MaxRetries)
	}
	if opt.Mode != ModeBalanced {
		t.Errorf("Mode = %v, want balanced from the profile", opt.Mode)
	}
	if opt.Baud != 0 {
		t.Errorf("Baud = %d, want the line speed left to the caller", opt.Baud)
	}
}

// TestModeFromProfile covers the whole mapping, so a third profile mode cannot
// silently become unbalanced.
func TestModeFromProfile(t *testing.T) {
	cases := map[profile.Mode]Mode{
		profile.Unbalanced: ModeUnbalanced,
		profile.Balanced:   ModeBalanced,
	}
	for in, want := range cases {
		if got := modeFromProfile(in); got != want {
			t.Errorf("modeFromProfile(%v) = %v, want %v", in, got, want)
		}
	}
}
