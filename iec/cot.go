package iec

import "fmt"

// COT is the cause of transmission (IEC 60870-5-3).
type COT uint8

// Causes of transmission defined by IEC 60870-5-3 and the profiles.
const (
	COTPeriodic             COT = 1
	COTBackground           COT = 2
	COTSpontaneous          COT = 3
	COTInitialized          COT = 4
	COTRequest              COT = 5
	COTActivation           COT = 6
	COTActivationConfirm    COT = 7
	COTDeactivation         COT = 8
	COTDeactivationConfirm  COT = 9
	COTActivationTerminated COT = 10
	COTReturnRemote         COT = 11
	COTReturnLocal          COT = 12
	COTFileTransfer         COT = 13
	COTInterrogatedStation  COT = 20
	COTInterrogatedGroup1   COT = 21
	COTRequestCounter       COT = 37
	COTUnknownType          COT = 44
	COTUnknownCause         COT = 45
	COTUnknownCommonAddress COT = 46
	COTUnknownObjectAddress COT = 47
)

// Cause carries the six-bit reason plus the P/N and Test flags.
type Cause struct {
	Reason COT
	PN     bool
	Test   bool
}

// Byte renders the cause octet.
func (c Cause) Byte() uint8 {
	b := uint8(c.Reason) & 0x3f
	if c.PN {
		b |= 0x40
	}
	if c.Test {
		b |= 0x80
	}
	return b
}

// CauseFrom decodes a cause octet.
func CauseFrom(b uint8) Cause {
	return Cause{Reason: COT(b & 0x3f), PN: b&0x40 != 0, Test: b&0x80 != 0}
}

func (c Cause) String() string {
	s := fmt.Sprintf("COT(%d)", uint8(c.Reason))
	if c.PN {
		s += "+PN"
	}
	if c.Test {
		s += "+T"
	}
	return s
}
