// Package dv3k frames the packets of a DVSI AMBE-3000 vocoder chip.
//
// A packet is a start byte (0x61), the length of its fields (two bytes, big
// endian), its type, then the fields, the first of which starts with its ID.
// The server passes packets on without looking into the fields, except to see
// whether a control packet resets the chip or sets its rate.
package dv3k

import (
	"bytes"
	"encoding/binary"
)

const (
	start     = 0x61
	headerLen = 4

	// MaxFields bounds a packet's length: the longest packet in normal use,
	// 160 samples with optional fields and parity, stays under 400 bytes. A
	// header that says more is noise.
	MaxFields = 512
)

// Packet types.
const (
	Control = 0x00
	Channel = 0x01 // coded voice
	Speech  = 0x02 // samples
)

// IDs of the control fields.
const (
	FieldECMode     = 0x05
	FieldDCMode     = 0x06
	FieldRateT      = 0x09 // a rate by its number in the chip's table
	FieldRateP      = 0x0A // a rate by its parameters
	FieldInit       = 0x0B // forget the voice heard so far
	FieldLowPower   = 0x10
	FieldChannelFmt = 0x15
	FieldSpeechFmt  = 0x16
	FieldCodecStart = 0x2A
	FieldCodecStop  = 0x2B
	FieldParity     = 0x2F // in packets of all types
	FieldProductID  = 0x30
	FieldVersion    = 0x31
	FieldCompand    = 0x32
	FieldReset      = 0x33
	FieldSoftReset  = 0x34 // reset with a configuration in place of the pins
	FieldHalt       = 0x35
	FieldGetCfg     = 0x36
	FieldReadCfg    = 0x37
	FieldReady      = 0x39 // the chip's answer to a reset
	FieldParityMode = 0x3F
	FieldDiscard    = 0x48
	FieldDelayNUS   = 0x49
	FieldDelayNNS   = 0x4A
	FieldGain       = 0x4B

	// FieldChannel0 comes first in a packet of any type and says that the
	// rest is for the chip's channel 0. The IDs after it are for the other
	// channels of a chip that has more.
	FieldChannel0 = 0x40
)

// IDs of the fields of coded voice and of samples.
const (
	FieldSpeechData  = 0x00
	FieldChannelData = 0x01
	FieldCMode       = 0x02
	FieldSamples     = 0x03
	FieldTone        = 0x08
	FieldSoftBits    = 0x17 // channel data with 4 bits for each
)

// New builds a packet without a parity field.
func New(typ byte, fields ...byte) []byte {
	p := make([]byte, headerLen, headerLen+len(fields))
	p[0] = start
	binary.BigEndian.PutUint16(p[1:], uint16(len(fields)))
	p[3] = typ
	return append(p, fields...)
}

// NewParity builds a packet that ends with a parity field: its ID, then the
// XOR of every byte between the start byte and the parity itself.
func NewParity(typ byte, fields ...byte) []byte {
	p := New(typ, append(append([]byte(nil), fields...), FieldParity, 0)...)
	var x byte
	for _, b := range p[1 : len(p)-1] {
		x ^= b
	}
	p[len(p)-1] = x
	return p
}

// size is the length of the packet b starts with, from its header. ok is
// false if b, as far as it goes, cannot be the start of a packet; size is 0
// if the header is not complete yet.
func size(b []byte) (n int, ok bool) {
	if len(b) > 0 && b[0] != start {
		return 0, false
	}
	if len(b) < headerLen {
		return 0, true
	}
	fields := int(binary.BigEndian.Uint16(b[1:]))
	if fields == 0 || fields > MaxFields || b[3] > Speech {
		return 0, false
	}
	return headerLen + fields, true
}

// Split cuts b, for which Whole is true, into its packets.
func Split(b []byte) (out [][]byte) {
	for len(b) > 0 {
		n, ok := size(b)
		if !ok || n == 0 || n > len(b) {
			return out
		}
		out = append(out, b[:n])
		b = b[n:]
	}
	return out
}

// Whole reports whether b is one or more whole packets and nothing else.
func Whole(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for len(b) > 0 {
		n, ok := size(b)
		if !ok || n == 0 || n > len(b) {
			return false
		}
		b = b[n:]
	}
	return true
}

// ControlField returns the ID and data of the first field of a control
// packet, up to the end of the packet. ok is false for any other packet.
func ControlField(p []byte) (id byte, data []byte, ok bool) {
	if len(p) <= headerLen || p[0] != start || p[3] != Control {
		return 0, nil, false
	}
	return p[headerLen], p[headerLen+1:], true
}

// IsReset reports whether p asks the chip to reset.
func IsReset(p []byte) bool {
	id, _, ok := ControlField(p)
	return ok && (id == FieldReset || id == FieldSoftReset)
}

// Splitter cuts a byte stream into packets. Bytes that cannot belong to a
// packet are skipped.
type Splitter struct{ buf []byte }

// Partial reports whether the start of a packet is waiting for the rest.
func (s *Splitter) Partial() bool { return len(s.buf) > 0 }

// Discard gives up the first byte of an unfinished packet, so that what
// follows it is looked at again, and returns the packets found there.
func (s *Splitter) Discard() [][]byte {
	if len(s.buf) > 0 {
		s.buf = s.buf[1:]
	}
	return s.Feed(nil)
}

// Feed adds b and returns the packets that are now complete.
func (s *Splitter) Feed(b []byte) [][]byte {
	s.buf = append(s.buf, b...)
	var out [][]byte
	for {
		i := bytes.IndexByte(s.buf, start)
		if i < 0 {
			s.buf = nil
			return out
		}
		s.buf = s.buf[i:]
		n, ok := size(s.buf)
		switch {
		case !ok:
			s.buf = s.buf[1:]
		case n == 0 || n > len(s.buf):
			return out
		default:
			out = append(out, bytes.Clone(s.buf[:n]))
			s.buf = s.buf[n:]
		}
	}
}
