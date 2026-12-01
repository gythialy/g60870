package station

import (
	"github.com/gythialy/g60870/iec"
)

// answerCounterInterrogation answers C_CI_NA_1 with the counter points the QCC
// asks for. The QCC group bits select a group; the freeze and reset bits are
// accepted but this implementation has no counter freeze storage, so they do
// not change the answer.
func (o *Outstation) answerCounterInterrogation(a *iec.ASDU) []Frame {
	if len(a.Objects) != 1 {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CCINA1, nil, iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
	}
	req, ok := a.Objects[0].(*iec.CounterInterrogation)
	if !ok {
		return []Frame{{ASDU: confirmASDU(o.opts.CA, iec.CCINA1, a.Objects[0], iec.COTUnknownObjectAddress, true), Prio: PrioInterrogation}}
	}
	points := o.store.Snapshot()
	counters := make([]Point, 0, len(points))
	group := int(req.QCC & 0x1f)
	for _, p := range points {
		if p.Kind != KindCounter {
			continue
		}
		if group > 4 && group-4 <= GroupCount && p.Group != group-4 {
			continue
		}
		counters = append(counters, p)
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
