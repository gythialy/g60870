package station

import (
	"github.com/gythialy/g60870/iec"
)

// answerCounterInterrogation answers C_CI_NA_1. The RQT field selects the
// group; the FRZ field either hands back the counters (0) or moves them through
// the frozen snapshot (1-3). A freeze or a reset is confirmed on its own: the
// standard gives it neither readings nor a termination frame.
func (o *Outstation) answerCounterInterrogation(a *iec.ASDU) []Frame {
	if len(a.Objects) != 1 {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CCINA1, nil, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
	}
	req, ok := a.Objects[0].(*iec.CounterInterrogation)
	if !ok {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CCINA1, a.Objects[0], iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
	}
	if CounterRequest(req.QCC) > qccMaxRqt {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CCINA1, req, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
	}
	counters := o.counterPoints(req.QCC)
	if frz := CounterFreezeQualifier(req.QCC); frz != CounterRead {
		o.applyCounterFreeze(frz, counters)
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CCINA1, req, iec.COTActivationConfirm, false), Prio: PrioInterrogation}}
	}
	frames := []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CCINA1, req, iec.COTActivationConfirm, false), Prio: PrioInterrogation}}
	data, err := buildDataFrames(counters, o.opts.CA, iec.Cause{Reason: iec.COTRequestCounter}, o.opts.Fields, o.opts.Interrogation)
	if err != nil {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CCINA1, req, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
	}
	for _, d := range data {
		frames = append(frames, Frame{ASDU: d, Prio: PrioInterrogation})
	}
	frames = append(frames, Frame{ASDU: confirmASDU(o.opts.CA, iec.CCINA1, req, iec.COTActivationTerminated, false), Prio: PrioInterrogation})
	return frames
}

// counterPoints returns the counters the RQT field selects, in address order.
// A read reports the frozen copy where one exists, because a frozen counter
// stays frozen until the next freeze or reset; group 5 is the general request
// and selects every counter.
func (o *Outstation) counterPoints(qcc uint8) []Point {
	rqt := CounterRequest(qcc)
	read := CounterFreezeQualifier(qcc) == CounterRead
	var out []Point
	for _, p := range o.store.Snapshot() {
		if p.Kind != KindCounter {
			continue
		}
		if rqt < CounterGeneral && p.Group != int(rqt) {
			continue
		}
		if read {
			if f, ok := o.frozen.get(p.IOA); ok {
				p.Value = &f
			}
		}
		out = append(out, p)
	}
	return out
}

// applyCounterFreeze moves the running counters through the frozen snapshot:
// FRZ 1 copies, 2 copies and clears, 3 clears without copying.
func (o *Outstation) applyCounterFreeze(frz uint8, counters []Point) {
	for _, p := range counters {
		cur, ok := p.Value.(*iec.Counter)
		if !ok {
			continue
		}
		switch frz {
		case CounterFreeze:
			o.frozen.put(p.IOA, *cur)
			continue
		case CounterFreezeReset:
			o.frozen.put(p.IOA, *cur)
		case CounterReset:
			o.frozen.drop(p.IOA)
		default:
			continue
		}
		zero := *cur
		// The reset clears the running counter, not the frozen copy, which is
		// what makes a freeze-then-reset pair readable afterwards.
		zero.Count, zero.Seq, zero.Carry, zero.Adjusted = 0, 0, false, false
		p.Value = &zero
		_ = o.store.SetWithCause(p, iec.COTRequestCounter)
	}
}

// answerParameter stores one P_ME_* set-point and confirms it.
func (o *Outstation) answerParameter(a *iec.ASDU) []Frame {
	if len(a.Objects) != 1 {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, a.Type, nil, iec.COTUnknownObjectAddress, true), Prio: PrioCommand}}
	}
	p, ok := a.Objects[0].(*iec.Parameter)
	if !ok || parameterType(p.Kind) != a.Type {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, a.Type, a.Objects[0], iec.COTUnknownObjectAddress, true), Prio: PrioCommand}}
	}
	cp := *p
	o.paramMu.Lock()
	o.parameters[p.IOA] = &cp
	o.paramMu.Unlock()
	return []Frame{{ASDU: confirmASDU(o.opts.CA, a.Type, &cp, iec.COTActivationConfirm, false), Prio: PrioCommand}}
}

// answerParameterActivation confirms P_AC_NA_1 for a known parameter.
func (o *Outstation) answerParameterActivation(a *iec.ASDU) []Frame {
	if len(a.Objects) != 1 {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.PACNA1, nil, iec.COTUnknownObjectAddress, true), Prio: PrioCommand}}
	}
	act, ok := a.Objects[0].(*iec.ParameterActivation)
	if !ok {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.PACNA1, a.Objects[0], iec.COTUnknownObjectAddress, true), Prio: PrioCommand}}
	}
	o.paramMu.RLock()
	_, known := o.parameters[act.IOA]
	o.paramMu.RUnlock()
	if !known {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.PACNA1, act, iec.COTUnknownObjectAddress, true), Prio: PrioCommand}}
	}
	return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.PACNA1, act, iec.COTActivationConfirm, false), Prio: PrioCommand}}
}

// parameter returns the stored parameter at ioa.
func (o *Outstation) parameter(ioa uint32) (*iec.Parameter, bool) {
	o.paramMu.RLock()
	defer o.paramMu.RUnlock()
	p, ok := o.parameters[ioa]
	return p, ok
}

// parameterType maps a parameter encoding to its type identification.
func parameterType(k iec.ValueKind) iec.TypeID {
	switch k {
	case iec.KindNormalized:
		return iec.PMENA1
	case iec.KindScaled:
		return iec.PMENB1
	case iec.KindFloat:
		return iec.PMENC1
	}
	return 0
}
