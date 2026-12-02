package iec

import "fmt"

// TypeID is the application layer type identifier (IEC 60870-5-4).
type TypeID uint8

// Standard type identifiers used by this package.
const (
	MSPNA1  TypeID = 1
	MSPTA1  TypeID = 2
	MDPNA1  TypeID = 3
	MDPTA1  TypeID = 4
	MSTNA1  TypeID = 5
	MSTTA1  TypeID = 6
	MBONA1  TypeID = 7
	MBOTA1  TypeID = 8
	MMENA1  TypeID = 9
	MMETA1  TypeID = 10
	MMENB1  TypeID = 11
	MMETB1  TypeID = 12
	MMENC1  TypeID = 13
	MMETC1  TypeID = 14
	MITNA1  TypeID = 15
	MITTA1  TypeID = 16
	MEPTA1  TypeID = 17
	MEPTB1  TypeID = 18
	MEPTC1  TypeID = 19
	MPSNA1  TypeID = 20
	MMEND1  TypeID = 21
	MSPTB1  TypeID = 30
	MDPTB1  TypeID = 31
	MSTTB1  TypeID = 32
	MBOTB1  TypeID = 33
	MMETD1  TypeID = 34
	MMETE1  TypeID = 35
	MMETF1  TypeID = 36
	MITTBB1 TypeID = 37
	MEPTD1  TypeID = 38
	MEPTE1  TypeID = 39
	MEPTF1  TypeID = 40

	CSCNA1 TypeID = 45
	CDCNA1 TypeID = 46
	CRCNA1 TypeID = 47
	CSENA1 TypeID = 48
	CSENB1 TypeID = 49
	CSENC1 TypeID = 50
	CBONA1 TypeID = 51
	CSCTA1 TypeID = 58
	CDCTA1 TypeID = 59
	CRCTA1 TypeID = 60
	CSETA1 TypeID = 61
	CSETB1 TypeID = 62
	CSETC1 TypeID = 63
	CBOTA1 TypeID = 64

	MEINA1 TypeID = 70

	CICNA1 TypeID = 100
	CCINA1 TypeID = 101
	CRDNA1 TypeID = 102
	CCSNA1 TypeID = 103
	CTSNA1 TypeID = 104
	CRPNA1 TypeID = 105
	CCDNA1 TypeID = 106
	CTSTA1 TypeID = 107

	PMENA1 TypeID = 110
	PMENB1 TypeID = 111
	PMENC1 TypeID = 112
	PACNA1 TypeID = 113

	FFRNA1 TypeID = 120
	FSRNA1 TypeID = 121
	FSCNA1 TypeID = 122
	FLSNA1 TypeID = 123
	FAFNA1 TypeID = 124
	FSGNA1 TypeID = 125
	FDRTA1 TypeID = 126
	FSCNB1 TypeID = 127
)

// Category groups type identifiers by their role in the protocol.
type Category uint8

// Categories group type identifiers by protocol role.
const (
	CatMonitor Category = iota
	CatControl
	CatSystem
	CatParameter
	CatFile
	CatPrivate
	CatReserved
)

var typeNames = map[TypeID]string{
	MSPNA1: "M_SP_NA_1", MSPTA1: "M_SP_TA_1", MDPNA1: "M_DP_NA_1", MDPTA1: "M_DP_TA_1",
	MSTNA1: "M_ST_NA_1", MSTTA1: "M_ST_TA_1", MBONA1: "M_BO_NA_1", MBOTA1: "M_BO_TA_1",
	MMENA1: "M_ME_NA_1", MMETA1: "M_ME_TA_1", MMENB1: "M_ME_NB_1", MMETB1: "M_ME_TB_1",
	MMENC1: "M_ME_NC_1", MMETC1: "M_ME_TC_1", MITNA1: "M_IT_NA_1", MITTA1: "M_IT_TA_1",
	MEPTA1: "M_EP_TA_1", MEPTB1: "M_EP_TB_1", MEPTC1: "M_EP_TC_1", MPSNA1: "M_PS_NA_1",
	MMEND1: "M_ME_ND_1", MSPTB1: "M_SP_TB_1", MDPTB1: "M_DP_TB_1", MSTTB1: "M_ST_TB_1",
	MBOTB1: "M_BO_TB_1", MMETD1: "M_ME_TD_1", MMETE1: "M_ME_TE_1", MMETF1: "M_ME_TF_1",
	MITTBB1: "M_IT_TB_1", MEPTD1: "M_EP_TD_1", MEPTE1: "M_EP_TE_1", MEPTF1: "M_EP_TF_1",
	CSCNA1: "C_SC_NA_1", CDCNA1: "C_DC_NA_1", CRCNA1: "C_RC_NA_1", CSENA1: "C_SE_NA_1",
	CSENB1: "C_SE_NB_1", CSENC1: "C_SE_NC_1", CBONA1: "C_BO_NA_1", CSCTA1: "C_SC_TA_1",
	CDCTA1: "C_DC_TA_1", CRCTA1: "C_RC_TA_1", CSETA1: "C_SE_TA_1", CSETB1: "C_SE_TB_1",
	CSETC1: "C_SE_TC_1", CBOTA1: "C_BO_TA_1", MEINA1: "M_EI_NA_1", CICNA1: "C_IC_NA_1",
	CCINA1: "C_CI_NA_1", CRDNA1: "C_RD_NA_1", CCSNA1: "C_CS_NA_1", CTSNA1: "C_TS_NA_1",
	CRPNA1: "C_RP_NA_1", CCDNA1: "C_CD_NA_1", CTSTA1: "C_TS_TA_1", PMENA1: "P_ME_NA_1",
	PMENB1: "P_ME_NB_1", PMENC1: "P_ME_NC_1", PACNA1: "P_AC_NA_1", FFRNA1: "F_FR_NA_1",
	FSRNA1: "F_SR_NA_1", FSCNA1: "F_SC_NA_1", FLSNA1: "F_LS_NA_1", FAFNA1: "F_AF_NA_1",
	FSGNA1: "F_SG_NA_1", FDRTA1: "F_DR_TA_1", FSCNB1: "F_SC_NB_1",
}

// assigned reports whether the standard assigns a meaning to t. Reserved ranges
// and private ids return false.
func (t TypeID) assigned() bool {
	_, ok := typeNames[t]
	return ok
}

// String returns the standard mnemonic, or a generic form for unknown ids.
func (t TypeID) String() string {
	if n, ok := typeNames[t]; ok {
		return n
	}
	return fmt.Sprintf("TYPE_%d", uint8(t))
}

// Category classifies the type identifier.
func (t TypeID) Category() Category {
	switch {
	case t >= 1 && t <= 40:
		return CatMonitor
	case t >= 45 && t <= 69:
		return CatControl
	case t == 70 || (t >= 100 && t <= 107):
		return CatSystem
	case t >= 110 && t <= 113:
		return CatParameter
	case t >= 120 && t <= 127:
		return CatFile
	case t >= 128:
		return CatPrivate
	default:
		return CatReserved
	}
}

// IsCommand reports whether the type is a control-direction command, which may
// carry exactly one information object and never a sequence.
func (t TypeID) IsCommand() bool { return t >= 45 && t <= 69 }

// addrless reports whether the information object of t is the element alone.
// These system and parameter types define no information object address, so a
// conforming peer sends the qualifier or value straight after the ASDU header.
// Such an ASDU carries exactly one object and never a sequence.
//
// C_RD_NA_1 is not one of them: it has no element, but its address names the
// object to read.
func (t TypeID) addrless() bool {
	switch t {
	case MEINA1, CICNA1, CCINA1, CCSNA1, CTSNA1, CRPNA1, CCDNA1, CTSTA1,
		PMENA1, PMENB1, PMENC1, PACNA1:
		return true
	}
	return false
}

// addrlessElement is the element length of an addrless type, header excluded. It
// separates the standard form from the address-bearing one a peer may still
// send, and -1 marks a type addrless does not cover.
func addrlessElement(t TypeID) int {
	switch t {
	case MEINA1, CICNA1, CCINA1, CRPNA1, PACNA1:
		return 1
	case CTSNA1, CCDNA1:
		return 2
	case PMENA1, PMENB1:
		return 3
	case PMENC1:
		return 5
	case CCSNA1:
		return 7
	case CTSTA1:
		return 9
	}
	return -1
}
