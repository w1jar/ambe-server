package dv3k

import (
	"fmt"
)

// RateP is the parameters of a rate.
type RateP [12]byte

// The parameters of the rates that radio systems use.
var (
	RateDStar = RateP{0x01, 0x30, 0x07, 0x63, 0x40, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x48}
	RateFEC   = RateP{0x04, 0x31, 0x07, 0x54, 0x24, 0x00, 0x00, 0x00, 0x00, 0x00, 0x6F, 0x48}
	RateNoFEC = RateP{0x04, 0x31, 0x07, 0x54, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x70, 0x31}
)

// The last two by their numbers.
const (
	RateTFEC   = 33
	RateTNoFEC = 34
)

const (
	nameFEC   = "AMBE+2 3600 (DMR, YSF, NXDN)"
	nameNoFEC = "AMBE+2 2450 (no error correction)"
)

// RateAsked is the rate that a control packet sets, for people; "" if the
// packet does not start with one.
func RateAsked(p []byte) string {
	id, data, ok := ControlField(p)
	switch {
	case ok && id == FieldRateT && len(data) >= 1:
		switch data[0] {
		case RateTFEC:
			return nameFEC
		case RateTNoFEC:
			return nameNoFEC
		}
		return fmt.Sprintf("rate %d", data[0])
	case ok && id == FieldRateP && len(data) >= len(RateP{}):
		switch r := RateP(data); r {
		case RateDStar:
			return "AMBE 3600 (D-Star)"
		case RateFEC:
			return nameFEC
		case RateNoFEC:
			return nameNoFEC
		default:
			return fmt.Sprintf("rate % X", r[:])
		}
	}
	return ""
}

// RateAnswer reports whether p is the chip's answer to a rate, and whether
// the chip has accepted it.
func RateAnswer(p []byte) (accepted, is bool) {
	id, data, ok := ControlField(p)
	if !ok || len(data) == 0 || id != FieldRateT && id != FieldRateP {
		return false, false
	}
	return data[0] == 0, true
}
