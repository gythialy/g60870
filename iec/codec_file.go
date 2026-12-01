package iec

// decodeFile decodes the element of a file transfer type (types 120-127).
func decodeFile(d *Decoder, t TypeID, addr uint32, ar *Arena) (Object, error) {
	switch t {
	case FFRNA1:
		nof := d.U8()
		lof := d.U24()
		frq := d.U8()
		return ar.putFileReady(FileReady{IOA: addr, NOF: nof, LOF: lof, FRQ: frq}), nil
	case FSRNA1:
		nof := d.U8()
		nos := d.U8()
		los := d.U24()
		srq := d.U8()
		return ar.putFileSectionReady(FileSectionReady{IOA: addr, NOF: nof, NOS: nos, LOS: los, SRQ: srq}), nil
	case FSCNA1:
		nof := d.U8()
		nos := d.U8()
		scq := d.U8()
		return ar.putFileCall(FileCall{IOA: addr, NOF: nof, NOS: nos, SCQ: scq}), nil
	case FLSNA1:
		nof := d.U8()
		nos := d.U8()
		lsq := d.U8()
		chs := d.U8()
		return ar.putFileLastSection(FileLastSection{IOA: addr, NOF: nof, NOS: nos, LSQ: lsq, CHS: chs}), nil
	case FAFNA1:
		nof := d.U8()
		nos := d.U8()
		afq := d.U8()
		return ar.putFileAck(FileAck{IOA: addr, NOF: nof, NOS: nos, AFQ: afq}), nil
	case FSGNA1:
		nof := d.U8()
		nos := d.U8()
		los := d.U24()
		return ar.putFileSegment(FileSegment{IOA: addr, NOF: nof, NOS: nos, LOS: los, Data: takeTail(d)}), nil
	case FDRTA1:
		nof := d.U8()
		lof := d.U24()
		frq := d.U8()
		return ar.putFileDirectory(FileDirectory{IOA: addr, NOF: nof, LOF: lof, FRQ: frq, Data: takeTail(d)}), nil
	case FSCNB1:
		return ar.putFileQueryLog(FileQueryLog{IOA: addr, NOF: d.U8()}), nil
	}
	return nil, errNoCodec
}

// encodeFile writes the element of a file transfer type. A *File still goes
// through verbatim, the deprecated opaque path.
func encodeFile(e *Encoder, t TypeID, o Object) error {
	if raw, ok := o.(*File); ok {
		e.Append(raw.Data)
		return nil
	}
	switch t {
	case FFRNA1:
		v, ok := o.(*FileReady)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.NOF)
		e.U24(v.LOF)
		e.U8(v.FRQ)
	case FSRNA1:
		v, ok := o.(*FileSectionReady)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.NOF)
		e.U8(v.NOS)
		e.U24(v.LOS)
		e.U8(v.SRQ)
	case FSCNA1:
		v, ok := o.(*FileCall)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.NOF)
		e.U8(v.NOS)
		e.U8(v.SCQ)
	case FLSNA1:
		v, ok := o.(*FileLastSection)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.NOF)
		e.U8(v.NOS)
		e.U8(v.LSQ)
		e.U8(v.CHS)
	case FAFNA1:
		v, ok := o.(*FileAck)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.NOF)
		e.U8(v.NOS)
		e.U8(v.AFQ)
	case FSGNA1:
		v, ok := o.(*FileSegment)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.NOF)
		e.U8(v.NOS)
		e.U24(v.LOS)
		e.Append(v.Data)
	case FDRTA1:
		v, ok := o.(*FileDirectory)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.NOF)
		e.U24(v.LOF)
		e.U8(v.FRQ)
		e.Append(v.Data)
	default: // FSCNB1
		v, ok := o.(*FileQueryLog)
		if !ok {
			return typeMismatch(t, o)
		}
		e.U8(v.NOF)
	}
	return nil
}

// takeTail copies the rest of the frame. A segment payload outlives the receive
// buffer, so it may not alias it.
func takeTail(d *Decoder) []byte {
	n := d.Remaining()
	if n == 0 {
		return nil
	}
	out := make([]byte, n)
	copy(out, d.Bytes(n))
	return out
}

// fixedFileElement reports whether a file type's element has a fixed length, so
// octets left over after it are a framing error rather than a segment payload.
func fixedFileElement(t TypeID) bool {
	switch t {
	case FSGNA1, FDRTA1:
		return false
	}
	return true
}
