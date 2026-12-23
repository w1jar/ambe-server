package softchip

import "github.com/w1jar/ambe-server/internal/dv3k"

// field is one field of a packet, without its ID.
type field struct {
	id   byte
	data []byte
}

// controlLen is the length of the control fields that have data.
var controlLen = map[byte]int{
	fieldECMode: 2, fieldDCMode: 2, dv3k.FieldRateT: 1, dv3k.FieldRateP: 12, fieldInit: 1,
	fieldLowPower: 1, fieldChannelFmt: 2, fieldSpeechFmt: 2, fieldCodecStart: 1, fieldCompand: 1,
	dv3k.FieldSoftReset: 6, dv3k.FieldParityMode: 1,
	fieldDiscard: 2, fieldDelayNUS: 2, fieldDelayNNS: 2, fieldGain: 2,
}

// length is how long the data of the field at the start of b is, b[0] being
// its ID. ok is false if the field is not known.
func length(typ byte, b []byte) (n int, ok bool) {
	id := b[0]
	if id == dv3k.FieldParity {
		return 1, true
	}
	if typ == dv3k.Control {
		switch id {
		case dv3k.FieldProductID, dv3k.FieldVersion, dv3k.FieldReset, dv3k.FieldReady,
			fieldChannel0, fieldHalt, fieldGetCfg, fieldReadCfg, fieldCodecStop:
			return 0, true
		}
		n, ok = controlLen[id]
		return n, ok
	}
	count := 0
	if len(b) > 1 {
		count = int(b[1])
	}
	switch id {
	case fieldChannel0:
		return 0, true
	case fieldCMode, fieldTone:
		return 2, true
	}
	switch {
	case typ == dv3k.Speech && id == fieldSpeechData:
		return 1 + 2*count, true
	case typ == dv3k.Channel && id == fieldChannelData:
		return 1 + (count+7)/8, true
	case typ == dv3k.Channel && id == fieldSoftBits:
		return 1 + (count+1)/2, true
	case typ == dv3k.Channel && id == fieldSamples:
		return 1, true
	}
	return 0, false
}

// parse takes a packet apart, without its parity field. ok is false if a
// field is cut short or the parity is wrong. Behind a control field that is
// not known, the rest of the packet cannot be read: it is that field's data.
func parse(p []byte) (fields []field, ok bool) {
	typ, b := p[3], p[4:]
	for len(b) > 0 {
		n, known := length(typ, b)
		switch {
		case !known && typ != dv3k.Control:
			return nil, false
		case !known:
			n = len(b) - 1
		case n > len(b)-1:
			return nil, false
		}
		f := field{b[0], b[1 : 1+n]}
		b = b[1+n:]
		if f.id != dv3k.FieldParity {
			fields = append(fields, f)
			continue
		}
		var x byte
		for _, v := range p[1 : len(p)-1] {
			x ^= v
		}
		return fields, len(b) == 0 && x == f.data[0]
	}
	return fields, true
}
