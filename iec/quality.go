package iec

// Quality is the quality descriptor used by SIQ/DIQ/QDS-style elements. OV only
// applies to measured values; IV only appears in profile-specific variants.
type Quality struct {
	OV bool
	BL bool
	SB bool
	NT bool
	IV bool
}

// Byte renders the descriptor octet.
func (q Quality) Byte() uint8 {
	var b uint8
	if q.OV {
		b |= 0x01
	}
	if q.BL {
		b |= 0x20
	}
	if q.SB {
		b |= 0x40
	}
	if q.NT {
		b |= 0x80
	}
	return b
}

// QualityFrom decodes a descriptor octet.
func QualityFrom(b uint8) Quality {
	return Quality{OV: b&0x01 != 0, BL: b&0x20 != 0, SB: b&0x40 != 0, NT: b&0x80 != 0}
}

// ProtectionQuality is the QDS variant carried by protection events.
type ProtectionQuality struct {
	BL bool
	SB bool
	NT bool
	IV bool
}

// Byte renders the descriptor octet.
func (q ProtectionQuality) Byte() uint8 {
	var b uint8
	if q.BL {
		b |= 0x20
	}
	if q.SB {
		b |= 0x40
	}
	if q.NT {
		b |= 0x80
	}
	if q.IV {
		b |= 0x01
	}
	return b
}

// ProtectionQualityFrom decodes a protection descriptor octet.
func ProtectionQualityFrom(b uint8) ProtectionQuality {
	return ProtectionQuality{BL: b&0x20 != 0, SB: b&0x40 != 0, NT: b&0x80 != 0, IV: b&0x01 != 0}
}

// QualityFromSIQ reads the quality bits of a single point octet. Bit 0 carries
// the value (SPI), so it must never surface as OV.
func QualityFromSIQ(b uint8) Quality {
	return Quality{BL: b&0x20 != 0, SB: b&0x40 != 0, NT: b&0x80 != 0}
}

// QualityFromDIQ reads the quality bits of a double point octet. Bits 0-1 carry
// the value (DPI).
func QualityFromDIQ(b uint8) Quality {
	return Quality{BL: b&0x20 != 0, SB: b&0x40 != 0, NT: b&0x80 != 0}
}
