package iec

// Arena is the typed object storage DecodeArena fills in. It holds one slice per
// concrete object type, so a decode that reserves the arena up front neither
// boxes an object on the heap nor grows a slice while it hands objects out.
//
// An ASDU decoded into an arena points into that arena: the Arena must outlive
// the ASDU, and decoding into the same arena again invalidates the objects of
// the earlier result.
type Arena struct {
	single               []SinglePoint
	double               []DoublePoint
	step                 []StepPosition
	bitstring            []Bitstring32
	normalized           []Normalized
	scaled               []Scaled
	float                []Float
	counter              []Counter
	packed               []PackedSinglePoint
	protection           []ProtectionEvent
	endOfInit            []EndOfInit
	singleCmd            []SingleCommand
	doubleCmd            []DoubleCommand
	stepCmd              []RegulatingStep
	setpoint             []Setpoint
	bitstringCmd         []BitstringCommand
	interrogation        []Interrogation
	counterInterrogation []CounterInterrogation
	read                 []Read
	clockSync            []ClockSync
	testCommand          []TestCommand
	resetProcess         []ResetProcess
	delayAcquisition     []DelayAcquisition
	testWithTime         []TestWithTime
	parameter            []Parameter
	parameterActivation  []ParameterActivation
	fileReady            []FileReady
	fileSectionReady     []FileSectionReady
	fileCall             []FileCall
	fileLastSection      []FileLastSection
	fileAck              []FileAck
	fileSegment          []FileSegment
	fileDirectory        []FileDirectory
	fileQueryLog         []FileQueryLog
	raw                  []Raw
}

// Reserve makes room for n objects of type t and empties that type's slice. Only
// that type grows, so a caller can keep several decoded ASDUs alive at once.
//
// Call Reserve, or decode once, before handing an ASDU out: growing a slice
// moves its elements, which invalidates the pointers already returned.
func (ar *Arena) Reserve(t TypeID, n int) {
	if ar == nil || n <= 0 {
		return
	}
	switch {
	case t >= 128:
		reserve(&ar.raw, n)
	default:
		switch t {
		case MSPNA1, MSPTA1, MSPTB1:
			reserve(&ar.single, n)
		case MDPNA1, MDPTA1, MDPTB1:
			reserve(&ar.double, n)
		case MSTNA1, MSTTA1, MSTTB1:
			reserve(&ar.step, n)
		case MBONA1, MBOTA1, MBOTB1:
			reserve(&ar.bitstring, n)
		case MMENA1, MMETA1, MMEND1, MMETD1:
			reserve(&ar.normalized, n)
		case MMENB1, MMETB1, MMETE1:
			reserve(&ar.scaled, n)
		case MMENC1, MMETC1, MMETF1:
			reserve(&ar.float, n)
		case MITNA1, MITTA1, MITTBB1:
			reserve(&ar.counter, n)
		case MPSNA1:
			reserve(&ar.packed, n)
		case MEPTA1, MEPTB1, MEPTC1, MEPTD1, MEPTE1, MEPTF1:
			reserve(&ar.protection, n)
		case MEINA1:
			reserve(&ar.endOfInit, n)
		case CSCNA1, CSCTA1:
			reserve(&ar.singleCmd, n)
		case CDCNA1, CDCTA1:
			reserve(&ar.doubleCmd, n)
		case CRCNA1, CRCTA1:
			reserve(&ar.stepCmd, n)
		case CSENA1, CSENB1, CSENC1, CSETA1, CSETB1, CSETC1:
			reserve(&ar.setpoint, n)
		case CBONA1, CBOTA1:
			reserve(&ar.bitstringCmd, n)
		case CICNA1:
			reserve(&ar.interrogation, n)
		case CCINA1:
			reserve(&ar.counterInterrogation, n)
		case CRDNA1:
			reserve(&ar.read, n)
		case CCSNA1:
			reserve(&ar.clockSync, n)
		case CTSNA1:
			reserve(&ar.testCommand, n)
		case CRPNA1:
			reserve(&ar.resetProcess, n)
		case CCDNA1:
			reserve(&ar.delayAcquisition, n)
		case CTSTA1:
			reserve(&ar.testWithTime, n)
		case PMENA1, PMENB1, PMENC1:
			reserve(&ar.parameter, n)
		case PACNA1:
			reserve(&ar.parameterActivation, n)
		case FFRNA1:
			reserve(&ar.fileReady, n)
		case FSRNA1:
			reserve(&ar.fileSectionReady, n)
		case FSCNA1:
			reserve(&ar.fileCall, n)
		case FLSNA1:
			reserve(&ar.fileLastSection, n)
		case FAFNA1:
			reserve(&ar.fileAck, n)
		case FSGNA1:
			reserve(&ar.fileSegment, n)
		case FDRTA1:
			reserve(&ar.fileDirectory, n)
		case FSCNB1:
			reserve(&ar.fileQueryLog, n)
		}
	}
}

// reserve empties p and leaves it room for n elements, reallocating only when
// the capacity it already has is too small.
func reserve[T any](p *[]T, n int) {
	if cap(*p) < n {
		*p = make([]T, 0, n)
		return
	}
	*p = (*p)[:0]
}

// put appends v to *p and returns the address of the element it landed in. The
// slice must have room for it: growth would move the elements already returned.
func put[T any](p *[]T, v T) *T {
	*p = append(*p, v)
	return &(*p)[len(*p)-1]
}

// box returns v boxed on the heap: the allocating path DecodeInto takes. Only a
// missing arena reaches it, so an arena decode does not pay for it.
func box[T any](v T) *T {
	return &v
}

// The put* methods are the single place decodeValue takes object storage from:
// the arena when there is one, a fresh box otherwise. They exist one per type
// because the address of an arena field may only be taken once the arena is
// known to be non-nil — &ar.single on a nil Arena panics.

func (ar *Arena) putSingle(v SinglePoint) *SinglePoint {
	if ar == nil {
		return box(v)
	}
	return put(&ar.single, v)
}

func (ar *Arena) putDouble(v DoublePoint) *DoublePoint {
	if ar == nil {
		return box(v)
	}
	return put(&ar.double, v)
}

func (ar *Arena) putStep(v StepPosition) *StepPosition {
	if ar == nil {
		return box(v)
	}
	return put(&ar.step, v)
}

func (ar *Arena) putBitstring(v Bitstring32) *Bitstring32 {
	if ar == nil {
		return box(v)
	}
	return put(&ar.bitstring, v)
}

func (ar *Arena) putNormalized(v Normalized) *Normalized {
	if ar == nil {
		return box(v)
	}
	return put(&ar.normalized, v)
}

func (ar *Arena) putScaled(v Scaled) *Scaled {
	if ar == nil {
		return box(v)
	}
	return put(&ar.scaled, v)
}

func (ar *Arena) putFloat(v Float) *Float {
	if ar == nil {
		return box(v)
	}
	return put(&ar.float, v)
}

func (ar *Arena) putCounter(v Counter) *Counter {
	if ar == nil {
		return box(v)
	}
	return put(&ar.counter, v)
}

func (ar *Arena) putPacked(v PackedSinglePoint) *PackedSinglePoint {
	if ar == nil {
		return box(v)
	}
	return put(&ar.packed, v)
}

func (ar *Arena) putProtection(v ProtectionEvent) *ProtectionEvent {
	if ar == nil {
		return box(v)
	}
	return put(&ar.protection, v)
}

func (ar *Arena) putEndOfInit(v EndOfInit) *EndOfInit {
	if ar == nil {
		return box(v)
	}
	return put(&ar.endOfInit, v)
}

func (ar *Arena) putSingleCmd(v SingleCommand) *SingleCommand {
	if ar == nil {
		return box(v)
	}
	return put(&ar.singleCmd, v)
}

func (ar *Arena) putDoubleCmd(v DoubleCommand) *DoubleCommand {
	if ar == nil {
		return box(v)
	}
	return put(&ar.doubleCmd, v)
}

func (ar *Arena) putStepCmd(v RegulatingStep) *RegulatingStep {
	if ar == nil {
		return box(v)
	}
	return put(&ar.stepCmd, v)
}

func (ar *Arena) putSetpoint(v Setpoint) *Setpoint {
	if ar == nil {
		return box(v)
	}
	return put(&ar.setpoint, v)
}

func (ar *Arena) putBitstringCmd(v BitstringCommand) *BitstringCommand {
	if ar == nil {
		return box(v)
	}
	return put(&ar.bitstringCmd, v)
}

func (ar *Arena) putInterrogation(v Interrogation) *Interrogation {
	if ar == nil {
		return box(v)
	}
	return put(&ar.interrogation, v)
}

func (ar *Arena) putCounterInterrogation(v CounterInterrogation) *CounterInterrogation {
	if ar == nil {
		return box(v)
	}
	return put(&ar.counterInterrogation, v)
}

func (ar *Arena) putRead(v Read) *Read {
	if ar == nil {
		return box(v)
	}
	return put(&ar.read, v)
}

func (ar *Arena) putClockSync(v ClockSync) *ClockSync {
	if ar == nil {
		return box(v)
	}
	return put(&ar.clockSync, v)
}

func (ar *Arena) putTestCommand(v TestCommand) *TestCommand {
	if ar == nil {
		return box(v)
	}
	return put(&ar.testCommand, v)
}

func (ar *Arena) putResetProcess(v ResetProcess) *ResetProcess {
	if ar == nil {
		return box(v)
	}
	return put(&ar.resetProcess, v)
}

func (ar *Arena) putDelayAcquisition(v DelayAcquisition) *DelayAcquisition {
	if ar == nil {
		return box(v)
	}
	return put(&ar.delayAcquisition, v)
}

func (ar *Arena) putTestWithTime(v TestWithTime) *TestWithTime {
	if ar == nil {
		return box(v)
	}
	return put(&ar.testWithTime, v)
}

func (ar *Arena) putParameter(v Parameter) *Parameter {
	if ar == nil {
		return box(v)
	}
	return put(&ar.parameter, v)
}

func (ar *Arena) putParameterActivation(v ParameterActivation) *ParameterActivation {
	if ar == nil {
		return box(v)
	}
	return put(&ar.parameterActivation, v)
}

func (ar *Arena) putFileReady(v FileReady) *FileReady {
	if ar == nil {
		return box(v)
	}
	return put(&ar.fileReady, v)
}

func (ar *Arena) putFileSectionReady(v FileSectionReady) *FileSectionReady {
	if ar == nil {
		return box(v)
	}
	return put(&ar.fileSectionReady, v)
}

func (ar *Arena) putFileCall(v FileCall) *FileCall {
	if ar == nil {
		return box(v)
	}
	return put(&ar.fileCall, v)
}

func (ar *Arena) putFileLastSection(v FileLastSection) *FileLastSection {
	if ar == nil {
		return box(v)
	}
	return put(&ar.fileLastSection, v)
}

func (ar *Arena) putFileAck(v FileAck) *FileAck {
	if ar == nil {
		return box(v)
	}
	return put(&ar.fileAck, v)
}

func (ar *Arena) putFileSegment(v FileSegment) *FileSegment {
	if ar == nil {
		return box(v)
	}
	return put(&ar.fileSegment, v)
}

func (ar *Arena) putFileDirectory(v FileDirectory) *FileDirectory {
	if ar == nil {
		return box(v)
	}
	return put(&ar.fileDirectory, v)
}

func (ar *Arena) putFileQueryLog(v FileQueryLog) *FileQueryLog {
	if ar == nil {
		return box(v)
	}
	return put(&ar.fileQueryLog, v)
}

func (ar *Arena) putRaw(v Raw) *Raw {
	if ar == nil {
		return box(v)
	}
	return put(&ar.raw, v)
}
