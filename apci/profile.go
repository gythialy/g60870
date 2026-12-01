package apci

import "github.com/gythialy/go60870/profile"

// OptionsFromProfile returns the session options of one profile: the k and w
// windows and the t1, t2 and t3 timers. They are the only parameters this layer
// takes from a profile, so a 101 profile, which carries no windows, is not a
// valid argument; normalize then fills the windows from profile.IEC104.
//
// Everything else in Options describes the transport or the caller (TLS,
// logging, clock, recorder) and stays with the caller, which can override any
// field of the result:
//
//	opts := apci.OptionsFromProfile(profile.DL5104)
//	opts.Logger, opts.Recorder = log, rec
func OptionsFromProfile(p profile.Profile) Options {
	return Options{K: p.K, W: p.W, T1: p.T1, T2: p.T2, T3: p.T3}
}
