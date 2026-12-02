package iec

import "math"

// decodeSystem decodes the elements of the system direction (type 70, types
// 100-107) and of the parameter direction (types 110-113).
func decodeSystem(d *Decoder, t TypeID, addr uint32, ar *Arena) (Object, error) {
	switch t {
	case MEINA1:
		return ar.putEndOfInit(EndOfInit{IOA: addr, Cause: d.U8()}), nil
	case CICNA1:
		return ar.putInterrogation(Interrogation{IOA: addr, QOI: d.U8()}), nil
	case CCINA1:
		return ar.putCounterInterrogation(CounterInterrogation{IOA: addr, QCC: d.U8()}), nil
	case CRDNA1:
		return ar.putRead(Read{IOA: addr}), nil
	case CCSNA1:
		return ar.putClockSync(ClockSync{IOA: addr, T: decodeCP56(d)}), nil
	case CTSNA1:
		return ar.putTestCommand(TestCommand{IOA: addr, Pattern: d.U16()}), nil
	case CRPNA1:
		return ar.putResetProcess(ResetProcess{IOA: addr, QRP: d.U8()}), nil
	case CCDNA1:
		return ar.putDelayAcquisition(DelayAcquisition{IOA: addr, Elapsed: decodeCP16(d).Ms}), nil
	case CTSTA1:
		seq := d.U16()
		return ar.putTestWithTime(TestWithTime{IOA: addr, Seq: seq, T: decodeCP56(d)}), nil
	// A parameter element is the value first and the qualifier last (§7.3.5),
	// which is what lib60870 and go-iecp5 write.
	case PMENA1:
		n := int16(d.U16())
		return ar.putParameter(Parameter{IOA: addr, Kind: KindNormalized, N: n, Qual: d.U8()}), nil
	case PMENB1:
		s := int16(d.U16())
		return ar.putParameter(Parameter{IOA: addr, Kind: KindScaled, S: s, Qual: d.U8()}), nil
	case PMENC1:
		f := decodeFloat32(d)
		return ar.putParameter(Parameter{IOA: addr, Kind: KindFloat, F: f, Qual: d.U8()}), nil
	case PACNA1:
		return ar.putParameterActivation(ParameterActivation{IOA: addr, QPA: d.U8()}), nil
	}
	return nil, errNoCodec
}

// encodeSystem writes the element of a system or parameter type.
func encodeSystem(e *Encoder, t TypeID, o Object) error {
	switch t {
	case MEINA1:
		v, ok := o.(*EndOfInit)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.Cause)
	case CICNA1:
		v, ok := o.(*Interrogation)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.QOI)
	case CCINA1:
		v, ok := o.(*CounterInterrogation)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.QCC)
	case CRDNA1:
		if _, ok := o.(*Read); !ok {
			return typeMismatch(t, o)
		}
	case CCSNA1:
		v, ok := o.(*ClockSync)
		if !ok {
			return typeMismatch(t, o)
		}
		encodeCP56(e, v.T)
	case CTSNA1:
		v, ok := o.(*TestCommand)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U16(v.Pattern)
	case CRPNA1:
		v, ok := o.(*ResetProcess)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.QRP)
	case CCDNA1:
		v, ok := o.(*DelayAcquisition)
		if !ok {
			return typeMismatch(t, o)
		}
		encodeCP16(e, CP16Time2a{Ms: v.Elapsed})
	case CTSTA1:
		v, ok := o.(*TestWithTime)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U16(v.Seq)
		encodeCP56(e, v.T)
	case PMENA1, PMENB1, PMENC1:
		v, ok := o.(*Parameter)
		if !ok {
			return typeMismatch(t, o)
		}
		switch t {
		case PMENA1:
			e.U16(uint16(v.N))
		case PMENB1:
			e.U16(uint16(v.S))
		default:
			e.U32(math.Float32bits(v.F))
		}
		e.U8(v.Qual)
	case PACNA1:
		v, ok := o.(*ParameterActivation)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.QPA)
	default:
		return errNoCodec
	}
	return nil
}
