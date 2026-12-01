package apci

import (
	"errors"
	"testing"
	"time"

	"github.com/gythialy/g60870/iec"
	"github.com/gythialy/g60870/profile"
)

// TestNormalizeMatchesProfile pins the session defaults to profile.IEC104 field
// by field. Editing the default on one side without the other breaks here
// instead of letting the package and the profile drift apart in the field.
func TestNormalizeMatchesProfile(t *testing.T) {
	got, err := Options{}.normalize()
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got.K != profile.IEC104.K {
		t.Errorf("K = %d, want profile.IEC104.K = %d", got.K, profile.IEC104.K)
	}
	if got.W != profile.IEC104.W {
		t.Errorf("W = %d, want profile.IEC104.W = %d", got.W, profile.IEC104.W)
	}
	if got.T1 != profile.IEC104.T1 {
		t.Errorf("T1 = %s, want profile.IEC104.T1 = %s", got.T1, profile.IEC104.T1)
	}
	if got.T2 != profile.IEC104.T2 {
		t.Errorf("T2 = %s, want profile.IEC104.T2 = %s", got.T2, profile.IEC104.T2)
	}
	if got.T3 != profile.IEC104.T3 {
		t.Errorf("T3 = %s, want profile.IEC104.T3 = %s", got.T3, profile.IEC104.T3)
	}
	if got.Clock == nil {
		t.Error("normalize left the clock unset")
	}
	if got.Recorder != nil {
		t.Error("normalize invented a recorder")
	}
}

// TestOptionsFromProfileCopiesTheWindowsAndTimers proves a profile reaches the
// session unchanged, including one that is not a preset.
func TestOptionsFromProfileCopiesTheWindowsAndTimers(t *testing.T) {
	p := profile.DL5104.With(
		profile.WithWindows(5, 3),
		profile.WithT1(9*time.Second),
		profile.WithT2(4*time.Second),
		profile.WithT3(12*time.Second),
	)
	got, err := OptionsFromProfile(p).normalize()
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got.K != 5 || got.W != 3 {
		t.Errorf("windows = %d/%d, want 5/3 from the profile", got.K, got.W)
	}
	if got.T1 != 9*time.Second || got.T2 != 4*time.Second || got.T3 != 12*time.Second {
		t.Errorf("timers = %s/%s/%s, want 9s/4s/12s from the profile", got.T1, got.T2, got.T3)
	}

	// The preset itself is the documented default: nothing to override, nothing
	// to validate away.
	preset, err := OptionsFromProfile(profile.IEC104).normalize()
	if err != nil {
		t.Fatalf("normalize(IEC104): %v", err)
	}
	if preset.K != profile.IEC104.K || preset.W != profile.IEC104.W {
		t.Errorf("IEC104 windows = %d/%d", preset.K, preset.W)
	}
}

func TestNormalizeRejectsInvalidProfileAndFields(t *testing.T) {
	if _, err := (Options{Profile: profile.IEC104.With(profile.WithWindows(4, 8))}).normalize(); err == nil {
		t.Fatal("expected error for invalid profile")
	}
	if _, err := (Options{Fields: iec.FieldLengths{COT: 3, CA: 2, IOA: 3}}).normalize(); err == nil {
		t.Fatal("expected error for invalid fields")
	}
}

func TestProtocolErrorIs(t *testing.T) {
	e := &ProtocolError{Fault: faultBadLength, Detail: "x"}
	target := &ProtocolError{Fault: faultBadLength}
	if !errors.Is(e, target) {
		t.Fatal("Is should match by fault")
	}
	// iec errors import needed? use errors
	_ = errors.New
}
