package capture

import "github.com/gythialy/g60870/iec"

// Filter selects telegrams by decoded fields. The zero value matches every
// frame. Set fields combine with AND; an empty slice does not constrain.
//
// A frame that cannot be decoded is kept: a filter must not hide a malformed
// telegram, because that is exactly the frame an operator needs to see.
type Filter struct {
	// CA constrains the common address. Zero means any.
	CA uint16
	// IOA constrains the information object address. Zero means any.
	IOA uint32
	// COT constrains the cause of transmission. Zero means any.
	COT iec.COT
	// Types constrains the type identification. Empty means any.
	Types []iec.TypeID
	// Categories constrains the type category. Empty means any.
	Categories []iec.Category
	// Fields is the ASDU header layout of the recorded frames. Zero uses
	// IEC 104.
	Fields iec.FieldLengths
}

// Match reports whether pdu passes the filter. Undecodable frames always pass.
func (f *Filter) Match(pdu []byte) bool {
	if f == nil {
		return true
	}
	fl := f.Fields
	if fl == (iec.FieldLengths{}) {
		fl = iec.IEC104Fields()
	}
	a, err := iec.Decode(pdu, fl)
	if err != nil {
		return true
	}
	if f.CA != 0 && a.CA != f.CA {
		return false
	}
	if f.COT != 0 && a.Cause.Reason != f.COT {
		return false
	}
	if len(f.Types) > 0 && !containsType(f.Types, a.Type) {
		return false
	}
	if len(f.Categories) > 0 && !containsCategory(f.Categories, a.Type.Category()) {
		return false
	}
	if f.IOA != 0 {
		found := false
		for _, o := range a.Objects {
			if o.Addr() == f.IOA {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func containsType(set []iec.TypeID, t iec.TypeID) bool {
	for _, v := range set {
		if v == t {
			return true
		}
	}
	return false
}

func containsCategory(set []iec.Category, c iec.Category) bool {
	for _, v := range set {
		if v == c {
			return true
		}
	}
	return false
}
