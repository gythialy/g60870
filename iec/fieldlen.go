package iec

import "fmt"

// FieldLengths holds the system parameters that fix the ASDU header widths.
type FieldLengths struct {
	COT int
	CA  int
	IOA int
}

// IEC104Fields is the IEC 60870-5-104 default: 2/2/3.
func IEC104Fields() FieldLengths { return FieldLengths{COT: 2, CA: 2, IOA: 3} }

// DL5101Fields is the CSG 101 profile: 1/1/2.
func DL5101Fields() FieldLengths { return FieldLengths{COT: 1, CA: 1, IOA: 2} }

// Validate rejects impossible widths.
func (f FieldLengths) Validate() error {
	if f.COT != 1 && f.COT != 2 {
		return fmt.Errorf("%w: COT must be 1 or 2, got %d", ErrFieldLength, f.COT)
	}
	if f.CA != 1 && f.CA != 2 {
		return fmt.Errorf("%w: CA must be 1 or 2, got %d", ErrFieldLength, f.CA)
	}
	if f.IOA < 1 || f.IOA > 3 {
		return fmt.Errorf("%w: IOA must be 1..3, got %d", ErrFieldLength, f.IOA)
	}
	return nil
}

// Valid is the boolean form of Validate.
func (f FieldLengths) Valid() bool { return f.Validate() == nil }
