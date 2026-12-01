package ft12

import "github.com/gythialy/g60870/profile"

// OptionsFromProfile returns the bus options of one 101 profile: the link
// procedure, the link address width, the exchange timeout (the profile's t1) and
// the retry budget.
//
// The windows and t2/t3 are 104 parameters and have no place on a serial link,
// while baud, parity, the inter-frame gap and the polling cadence describe the
// line and this implementation rather than the profile, so they keep their
// defaults and can be overridden on the result:
//
//	opts := ft12.OptionsFromProfile(profile.DL5101)
//	opts.Baud, opts.Recorder = 1200, rec
func OptionsFromProfile(p profile.Profile) Options {
	return Options{
		Mode:       modeFromProfile(p.Mode),
		AddrLen:    p.LinkAddrLen,
		Timeout:    p.T1,
		MaxRetries: p.MaxRetries,
	}
}

// modeFromProfile maps the profile's link procedure onto the bus mode.
func modeFromProfile(m profile.Mode) Mode {
	if m == profile.Balanced {
		return ModeBalanced
	}
	return ModeUnbalanced
}
