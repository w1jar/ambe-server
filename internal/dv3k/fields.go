package dv3k

// Accepted and Refused are what the chip answers to a setting. Anything but
// Accepted is a no.
const (
	Accepted = 0
	Refused  = 1
)

// Field is one field of a packet.
type Field struct {
	ID   byte
	Data []byte
}

// controlLen is the length of the control fields that have data.
var controlLen = map[byte]int{
	FieldECMode: 2, FieldDCMode: 2, FieldRateT: 1, FieldRateP: 12, FieldInit: 1,
	FieldLowPower: 1, FieldChannelFmt: 2, FieldSpeechFmt: 2, FieldCodecStart: 1, FieldCompand: 1,
	FieldSoftReset: 6, FieldParityMode: 1,
	FieldDiscard: 2, FieldDelayNUS: 2, FieldDelayNNS: 2, FieldGain: 2,
}

// length is how long the data of the field at the start of b is, b[0] being
// its ID. ok is false if the field is not known.
func length(typ byte, b []byte) (n int, ok bool) {
	id := b[0]
	switch id {
	case FieldParity:
		return 1, true
	case FieldChannel0, FieldChannel0 + 1, FieldChannel0 + 2:
		return 0, true
	}
	if typ == Control {
		switch id {
		case FieldProductID, FieldVersion, FieldReset, FieldReady,
			FieldHalt, FieldGetCfg, FieldReadCfg, FieldCodecStop:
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
	case FieldCMode, FieldTone:
		return 2, true
	}
	switch {
	case typ == Speech && id == FieldSpeechData:
		return 1 + 2*count, true
	case typ == Channel && id == FieldChannelData:
		return 1 + (count+7)/8, true
	case typ == Channel && id == FieldSoftBits:
		return 1 + (count+1)/2, true
	case typ == Channel && id == FieldSamples:
		return 1, true
	}
	return 0, false
}

// Parse takes a packet apart, without its parity field. ok is false if a
// field is cut short or the parity is wrong. Behind a control field that is
// not known, the rest of the packet cannot be read: it is that field's data.
func Parse(p []byte) (fields []Field, ok bool) {
	typ, b := p[3], p[4:]
	for len(b) > 0 {
		n, known := length(typ, b)
		switch {
		case !known && typ != Control:
			return nil, false
		case !known:
			n = len(b) - 1
		case n > len(b)-1:
			return nil, false
		}
		f := Field{b[0], b[1 : 1+n]}
		b = b[1+n:]
		if f.ID != FieldParity {
			fields = append(fields, f)
			continue
		}
		var x byte
		for _, v := range p[1 : len(p)-1] {
			x ^= v
		}
		return fields, len(b) == 0 && x == f.Data[0]
	}
	return fields, true
}
