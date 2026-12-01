package iec

import "testing"

// FuzzDecode checks that arbitrary bytes never panic the decoder and that a
// frame it accepts decodes to a stable shape on a second pass.
func FuzzDecode(f *testing.F) {
	seeds := []*ASDU{
		{Type: CICNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{&Interrogation{QOI: 20}}},
		{Type: MSPNA1, Cause: Cause{Reason: COTSpontaneous}, CA: 1, Objects: []Object{&SinglePoint{IOA: 1, Val: true}}},
		{Type: MMENC1, Cause: Cause{Reason: COTInterrogatedStation}, CA: 1, SQ: true, Objects: []Object{
			&Float{IOA: 10, Val: 1.5}, &Float{IOA: 11, Val: 2.5}}},
		{Type: CSCNA1, Cause: Cause{Reason: COTActivation}, CA: 1, Objects: []Object{&SingleCommand{IOA: 7, On: true}}},
	}
	for _, a := range seeds {
		if b, err := a.Encode(IEC104Fields()); err == nil {
			f.Add(b)
		}
	}

	fl := IEC104Fields()
	f.Fuzz(func(t *testing.T, b []byte) {
		first, err := Decode(b, fl)
		if err != nil {
			return
		}
		out, err := first.AppendTo(make([]byte, 0, 255), fl)
		if err != nil {
			return
		}
		second, err := Decode(out, fl)
		if err != nil {
			t.Fatalf("re-encoded frame does not decode: %v", err)
		}
		if second.Type != first.Type || len(second.Objects) != len(first.Objects) {
			t.Fatalf("unstable decode: %s/%d then %s/%d", first.Type, len(first.Objects), second.Type, len(second.Objects))
		}
	})
}
