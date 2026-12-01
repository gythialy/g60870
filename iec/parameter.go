package iec

import "fmt"

// ParameterValue is one parameter set-point. Kind selects the wire type:
// KindNormalized is P_ME_NA_1, KindScaled is P_ME_NB_1 and KindFloat is
// P_ME_NC_1. Qual is the QL byte; zero is the usual value.
type ParameterValue struct {
	Kind ValueKind
	N    int16
	S    int16
	F    float32
	Qual uint8
}

// Type reports the parameter type carrying v.
func (v ParameterValue) Type() (TypeID, error) {
	switch v.Kind {
	case KindNormalized:
		return PMENA1, nil
	case KindScaled:
		return PMENB1, nil
	case KindFloat:
		return PMENC1, nil
	default:
		return 0, fmt.Errorf("%w: parameter kind %d", ErrUnknownType, v.Kind)
	}
}

// Object returns the information object for v at ioa.
func (v ParameterValue) Object(ioa uint32) (Object, error) {
	if _, err := v.Type(); err != nil {
		return nil, err
	}
	return &Parameter{IOA: ioa, Kind: v.Kind, N: v.N, S: v.S, F: v.F, Qual: v.Qual}, nil
}
