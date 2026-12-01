package iec

// Object is one information object inside an ASDU. The IECObject marker keeps
// the interface closed to accidental implementations while still letting an
// extension package add its own type: implement Addr and IECObject, then
// register a Codec with Register.
type Object interface {
	Addr() uint32
	IECObject()
}

// ValueKind distinguishes the three numeric encodings used by setpoints and
// parameters, which share one struct shape.
type ValueKind uint8

// Numeric encodings used by setpoints and parameters.
const (
	KindNormalized ValueKind = iota
	KindScaled
	KindFloat
)

// SinglePoint is M_SP_NA_1, M_SP_TA_1 or M_SP_TB_1.
type SinglePoint struct {
	IOA uint32
	Val bool
	Q   Quality
	T   *CP56Time2a
}

// DoublePoint is M_DP_NA_1, M_DP_TA_1 or M_DP_TB_1. Val is the two-bit DPI.
type DoublePoint struct {
	IOA uint32
	Val uint8
	Q   Quality
	T   *CP56Time2a
}

// StepPosition is M_ST_NA_1, M_ST_TA_1 or M_ST_TB_1.
type StepPosition struct {
	IOA       uint32
	Val       int8
	Transient bool
	Q         Quality
	T         *CP56Time2a
}

// Bitstring32 is M_BO_NA_1, M_BO_TA_1 or M_BO_TB_1.
type Bitstring32 struct {
	IOA uint32
	Val uint32
	Q   Quality
	T   *CP56Time2a
}

// Normalized is M_ME_NA_1/TA/TD or M_ME_ND_1 (without quality).
type Normalized struct {
	IOA uint32
	Val int16
	Q   Quality
	T   *CP56Time2a
}

// Scaled is M_ME_NB_1/TA/TB.
type Scaled struct {
	IOA uint32
	Val int16
	Q   Quality
	T   *CP56Time2a
}

// Float is M_ME_NC_1/TC/TF.
type Float struct {
	IOA uint32
	Val float32
	Q   Quality
	T   *CP56Time2a
}

// Counter is M_IT_NA_1/TA/TB.
type Counter struct {
	IOA      uint32
	Count    int32
	Seq      uint8
	Carry    bool
	Adjusted bool
	Invalid  bool
	T        *CP56Time2a
}

// PackedSinglePoint is M_PS_NA_1.
type PackedSinglePoint struct {
	IOA uint32
	SP  uint16
	CD  uint16
	Q   Quality
}

// ProtectionEvent is M_EP_TA_1/TD_1 (single event), M_EP_TB_1/TE_1 (packed
// start) and M_EP_TC_1/TF_1 (output circuit). Event carries the raw octet.
type ProtectionEvent struct {
	IOA     uint32
	Event   uint8
	Q       ProtectionQuality
	Elapsed uint16
	T       *CP56Time2a
}

// EndOfInit is M_EI_NA_1.
type EndOfInit struct {
	IOA   uint32
	Cause uint8
}

// SingleCommand is C_SC_NA_1 or C_SC_TA_1.
type SingleCommand struct {
	IOA  uint32
	On   bool
	Qual CommandQualifier
	T    *CP56Time2a
}

// DoubleCommand is C_DC_NA_1 or C_DC_TA_1.
type DoubleCommand struct {
	IOA   uint32
	State uint8
	Qual  CommandQualifier
	T     *CP56Time2a
}

// RegulatingStep is C_RC_NA_1 or C_RC_TA_1.
type RegulatingStep struct {
	IOA  uint32
	Step uint8
	Qual CommandQualifier
	T    *CP56Time2a
}

// Setpoint is C_SE_NA_1/NB/NC and their time-tagged variants.
type Setpoint struct {
	IOA  uint32
	Kind ValueKind
	N    int16
	S    int16
	F    float32
	Qual SetpointQualifier
	T    *CP56Time2a
}

// BitstringCommand is C_BO_NA_1 or C_BO_TA_1.
type BitstringCommand struct {
	IOA uint32
	Val uint32
	T   *CP56Time2a
}

// Interrogation is C_IC_NA_1.
type Interrogation struct {
	IOA uint32
	QOI uint8
}

// CounterInterrogation is C_CI_NA_1.
type CounterInterrogation struct {
	IOA uint32
	QCC uint8
}

// Read is C_RD_NA_1.
type Read struct{ IOA uint32 }

// ClockSync is C_CS_NA_1.
type ClockSync struct {
	IOA uint32
	T   CP56Time2a
}

// TestCommand is C_TS_NA_1.
type TestCommand struct {
	IOA     uint32
	Pattern uint16
}

// ResetProcess is C_RP_NA_1.
type ResetProcess struct {
	IOA uint32
	QRP uint8
}

// DelayAcquisition is C_CD_NA_1.
type DelayAcquisition struct {
	IOA     uint32
	Elapsed uint16
}

// TestWithTime is C_TS_TA_1.
type TestWithTime struct {
	IOA uint32
	Seq uint16
	T   CP56Time2a
}

// Parameter is P_ME_NA_1/NB/NC.
type Parameter struct {
	IOA  uint32
	Kind ValueKind
	N    int16
	S    int16
	F    float32
	Qual uint8
}

// ParameterActivation is P_AC_NA_1.
type ParameterActivation struct {
	IOA uint32
	QPA uint8
}

// FileReady is F_FR_NA_1: a named file is ready for transfer.
type FileReady struct {
	IOA uint32
	NOF uint8  // name of file
	LOF uint32 // length of file in octets, 24 bits on the wire
	FRQ uint8  // qualifier of file ready
}

// FileSectionReady is F_SR_NA_1: a named section of a file is ready.
type FileSectionReady struct {
	IOA uint32
	NOF uint8  // name of file
	NOS uint8  // name of section
	LOS uint32 // length of section in octets, 24 bits on the wire
	SRQ uint8  // qualifier of section ready
}

// FileCall is F_SC_NA_1: call the directory, select a file or call a file or
// section.
type FileCall struct {
	IOA uint32
	NOF uint8 // name of file
	NOS uint8 // name of section
	SCQ uint8 // qualifier of file or section call
}

// FileLastSection is F_LS_NA_1: the last section or the last segment of a file.
type FileLastSection struct {
	IOA uint32
	NOF uint8 // name of file
	NOS uint8 // name of section
	LSQ uint8 // qualifier of last section or segment
	CHS uint8 // checksum
}

// FileAck is F_AF_NA_1: acknowledgement of a file or a section.
type FileAck struct {
	IOA uint32
	NOF uint8 // name of file
	NOS uint8 // name of section
	AFQ uint8 // qualifier of acknowledgement
}

// FileSegment is F_SG_NA_1: one segment of a file section. LOS travels as
// given: it is not derived from len(Data) on either side.
type FileSegment struct {
	IOA  uint32
	NOF  uint8  // name of file
	NOS  uint8  // name of section
	LOS  uint32 // length of section in octets, 24 bits on the wire
	Data []byte // segment payload, carried verbatim
}

// FileDirectory is F_DR_TA_1: the directory of a file transfer, optionally
// followed by a segment payload.
type FileDirectory struct {
	IOA  uint32
	NOF  uint8  // name of file
	LOF  uint32 // length of file in octets, 24 bits on the wire
	FRQ  uint8  // qualifier of file ready
	Data []byte // directory or segment payload, carried verbatim
}

// FileQueryLog is F_SC_NB_1: a query-log request that names a file.
type FileQueryLog struct {
	IOA uint32
	NOF uint8 // name of file
}

// File is the opaque payload of the file transfer types 120-127, which used to
// be decoded as one unparsed blob.
//
// Deprecated: the file types decode to FileReady, FileSectionReady, FileCall,
// FileLastSection, FileAck, FileSegment, FileDirectory and FileQueryLog. File
// stays only for encoding: a *File writes its bytes after the IOA verbatim.
type File struct {
	IOA  uint32
	Data []byte
}

// Raw carries an unregistered or private type (128-255).
type Raw struct {
	IOA  uint32
	Type TypeID
	Data []byte
}

// CommandQualifier is the QU/QL byte of a control command.
type CommandQualifier struct {
	Select bool
	Qual   uint8
}

// SetpointQualifier is the QL byte of a setpoint command.
type SetpointQualifier struct {
	Select bool
	Qual   uint8
}

// Addr implements Object.
func (o *SinglePoint) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *DoublePoint) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *StepPosition) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Bitstring32) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Normalized) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Scaled) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Float) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Counter) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *PackedSinglePoint) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *ProtectionEvent) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *EndOfInit) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *SingleCommand) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *DoubleCommand) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *RegulatingStep) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Setpoint) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *BitstringCommand) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Interrogation) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *CounterInterrogation) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Read) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *ClockSync) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *TestCommand) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *ResetProcess) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *DelayAcquisition) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *TestWithTime) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Parameter) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *ParameterActivation) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *FileReady) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *FileSectionReady) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *FileCall) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *FileLastSection) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *FileAck) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *FileSegment) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *FileDirectory) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *FileQueryLog) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *File) Addr() uint32 { return o.IOA }

// Addr implements Object.
func (o *Raw) Addr() uint32 { return o.IOA }

// IECObject implements Object.
func (*SinglePoint) IECObject() {}

// IECObject implements Object.
func (*DoublePoint) IECObject() {}

// IECObject implements Object.
func (*StepPosition) IECObject() {}

// IECObject implements Object.
func (*Bitstring32) IECObject() {}

// IECObject implements Object.
func (*Normalized) IECObject() {}

// IECObject implements Object.
func (*Scaled) IECObject() {}

// IECObject implements Object.
func (*Float) IECObject() {}

// IECObject implements Object.
func (*Counter) IECObject() {}

// IECObject implements Object.
func (*PackedSinglePoint) IECObject() {}

// IECObject implements Object.
func (*ProtectionEvent) IECObject() {}

// IECObject implements Object.
func (*EndOfInit) IECObject() {}

// IECObject implements Object.
func (*SingleCommand) IECObject() {}

// IECObject implements Object.
func (*DoubleCommand) IECObject() {}

// IECObject implements Object.
func (*RegulatingStep) IECObject() {}

// IECObject implements Object.
func (*Setpoint) IECObject() {}

// IECObject implements Object.
func (*BitstringCommand) IECObject() {}

// IECObject implements Object.
func (*Interrogation) IECObject() {}

// IECObject implements Object.
func (*CounterInterrogation) IECObject() {}

// IECObject implements Object.
func (*Read) IECObject() {}

// IECObject implements Object.
func (*ClockSync) IECObject() {}

// IECObject implements Object.
func (*TestCommand) IECObject() {}

// IECObject implements Object.
func (*ResetProcess) IECObject() {}

// IECObject implements Object.
func (*DelayAcquisition) IECObject() {}

// IECObject implements Object.
func (*TestWithTime) IECObject() {}

// IECObject implements Object.
func (*Parameter) IECObject() {}

// IECObject implements Object.
func (*ParameterActivation) IECObject() {}

// IECObject implements Object.
func (*FileReady) IECObject() {}

// IECObject implements Object.
func (*FileSectionReady) IECObject() {}

// IECObject implements Object.
func (*FileCall) IECObject() {}

// IECObject implements Object.
func (*FileLastSection) IECObject() {}

// IECObject implements Object.
func (*FileAck) IECObject() {}

// IECObject implements Object.
func (*FileSegment) IECObject() {}

// IECObject implements Object.
func (*FileDirectory) IECObject() {}

// IECObject implements Object.
func (*FileQueryLog) IECObject() {}

// IECObject implements Object.
func (*File) IECObject() {}

// IECObject implements Object.
func (*Raw) IECObject() {}

// WithTimeTag returns a shallow copy of o with t attached. Objects whose type
// cannot carry a tag are returned unchanged.
func WithTimeTag(o Object, t CP56Time2a) Object {
	switch v := o.(type) {
	case *SinglePoint:
		c := *v
		c.T = &t
		return &c
	case *DoublePoint:
		c := *v
		c.T = &t
		return &c
	case *StepPosition:
		c := *v
		c.T = &t
		return &c
	case *Bitstring32:
		c := *v
		c.T = &t
		return &c
	case *Normalized:
		c := *v
		c.T = &t
		return &c
	case *Scaled:
		c := *v
		c.T = &t
		return &c
	case *Float:
		c := *v
		c.T = &t
		return &c
	case *Counter:
		c := *v
		c.T = &t
		return &c
	case *ProtectionEvent:
		c := *v
		c.T = &t
		return &c
	case *SingleCommand:
		c := *v
		c.T = &t
		return &c
	case *DoubleCommand:
		c := *v
		c.T = &t
		return &c
	case *RegulatingStep:
		c := *v
		c.T = &t
		return &c
	case *Setpoint:
		c := *v
		c.T = &t
		return &c
	case *BitstringCommand:
		c := *v
		c.T = &t
		return &c
	}
	return o
}
