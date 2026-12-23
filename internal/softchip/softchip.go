// Package softchip is an AMBE-3000 chip in software: a byte stream that takes
// the chip's packets and answers them, with the coding of voice left to a
// Vocoder. Clients see no difference to a stick, but for the rates: it works
// only at the two that DMR and its relatives use.
package softchip

import (
	"encoding/binary"
	"io"
	"math"
	"sync"

	"github.com/w1jar/ambe-server/internal/ambe2"
	"github.com/w1jar/ambe-server/internal/dv3k"
)

// Samples is the length of a voice frame: 20 ms.
const Samples = 160

// PCM is a frame of voice samples.
type PCM [Samples]int16

// Vocoder codes voice.
type Vocoder interface {
	Encode(*PCM) (ambe2.Frame, error)
	Decode(ambe2.Frame) (*PCM, error)
	Close() error

	// Over is closed when the vocoder has ended by itself. Err then says why.
	Over() <-chan struct{}
	Err() error
}

// What the chip calls itself.
const (
	Product = "AMBE3000 software"
	Version = "md380-emu"
)

// Field IDs beyond those in dv3k.
const (
	fieldSpeechData  = 0x00
	fieldChannelData = 0x01
	fieldCMode       = 0x02
	fieldSamples     = 0x03
	fieldECMode      = 0x05
	fieldDCMode      = 0x06
	fieldTone        = 0x08
	fieldInit        = 0x0B
	fieldLowPower    = 0x10
	fieldChannelFmt  = 0x15
	fieldSpeechFmt   = 0x16
	fieldSoftBits    = 0x17 // channel data with 4 bits for each
	fieldCodecStart  = 0x2A
	fieldCodecStop   = 0x2B
	fieldCompand     = 0x32
	fieldHalt        = 0x35
	fieldGetCfg      = 0x36
	fieldReadCfg     = 0x37
	fieldCodecCfg    = 0x38
	fieldChannel0    = 0x40
	fieldDiscard     = 0x48
	fieldDelayNUS    = 0x49
	fieldDelayNNS    = 0x4A
	fieldGain        = 0x4B
)

// Status in the answer to a setting.
const (
	accepted = 0
	refused  = 1
)

// How the coded voice looks at a rate.
type format int

const (
	fec   format = iota // 72 bits, with error correction
	noFEC               // 49 bits
)

func (f format) bits() int {
	if f == noFEC {
		return 49
	}
	return 72
}

// Chip implements io.ReadWriteCloser.
type Chip struct {
	vocoder Vocoder
	split   dv3k.Splitter
	in      chan []byte
	done    chan struct{}
	close   func() error

	r *io.PipeReader
	w *io.PipeWriter

	// The state that a reset sets.
	format          format
	muted           bool // the rate asked for was refused
	parity          bool
	inGain, outGain float64
}

// New is a chip that has just been powered on.
func New(v Vocoder) *Chip {
	c := &Chip{vocoder: v, in: make(chan []byte, 64), done: make(chan struct{})}
	c.r, c.w = io.Pipe()
	c.close = sync.OnceValue(func() error {
		close(c.done)
		c.r.Close()
		return v.Close()
	})
	c.reset()
	go c.work()
	return c
}

func (c *Chip) reset() {
	c.format, c.muted, c.parity, c.inGain, c.outGain = fec, false, true, 1, 1
}

// Write takes packets. Like the chip, it loses them when they come faster
// than it can work.
func (c *Chip) Write(b []byte) (int, error) {
	for _, p := range c.split.Feed(b) {
		select {
		case <-c.done:
			return 0, io.ErrClosedPipe
		case c.in <- p:
		default:
		}
	}
	return len(b), nil
}

// Read gives the answers. It fails when the vocoder has failed.
func (c *Chip) Read(b []byte) (int, error) { return c.r.Read(b) }

func (c *Chip) Close() error { return c.close() }

func (c *Chip) work() {
	for {
		select {
		case <-c.done:
			return
		case <-c.vocoder.Over():
			c.w.CloseWithError(c.vocoder.Err())
			return
		case p := <-c.in:
			typ, body, err := c.answer(p)
			if err != nil {
				c.w.CloseWithError(err)
				return
			}
			if len(body) == 0 {
				continue
			}
			out := dv3k.New(typ, body...)
			if c.parity {
				out = dv3k.NewParity(typ, body...)
			}
			if _, err := c.w.Write(out); err != nil {
				return
			}
		}
	}
}

// answer does what p asks. An empty body is no answer.
func (c *Chip) answer(p []byte) (typ byte, body []byte, err error) {
	fields, ok := parse(p)
	if !ok {
		return 0, nil, nil // damaged
	}
	switch p[3] {
	case dv3k.Speech:
		if c.muted {
			return 0, nil, nil
		}
		pcm := &PCM{}
		for _, f := range fields {
			if f.id == fieldSpeechData {
				pcm = samples(f.data)
			}
		}
		c.amplify(pcm, c.inGain)
		frame, err := c.vocoder.Encode(pcm)
		if err != nil {
			return 0, nil, err
		}
		return dv3k.Channel, c.channelData(frame), nil
	case dv3k.Channel:
		if c.muted {
			return 0, nil, nil
		}
		frame, n := ambe2.Silence, Samples
		for _, f := range fields {
			switch f.id {
			case fieldChannelData, fieldSoftBits:
				frame = c.frame(f)
			case fieldSamples:
				n = int(f.data[0])
			}
		}
		pcm, err := c.vocoder.Decode(frame)
		if err != nil {
			return 0, nil, err
		}
		c.amplify(pcm, c.outGain)
		return dv3k.Speech, speechData(pcm, n), nil
	default:
		for _, f := range fields {
			if f.id == dv3k.FieldReset || f.id == dv3k.FieldSoftReset {
				c.reset()
				return dv3k.Control, []byte{dv3k.FieldReady}, nil
			}
			body = append(body, c.control(f)...)
		}
		return dv3k.Control, body, nil
	}
}

// control is the answer to one field of a control packet.
func (c *Chip) control(f field) []byte {
	status := byte(accepted)
	switch f.id {
	case dv3k.FieldRateT:
		switch f.data[0] {
		case dv3k.RateTFEC:
			c.format, c.muted = fec, false
		case dv3k.RateTNoFEC:
			c.format, c.muted = noFEC, false
		default:
			c.muted, status = true, refused
		}
	case dv3k.FieldRateP:
		switch dv3k.RateP(f.data) {
		case dv3k.RateFEC:
			c.format, c.muted = fec, false
		case dv3k.RateNoFEC:
			c.format, c.muted = noFEC, false
		default:
			c.muted, status = true, refused
		}
	case dv3k.FieldParityMode:
		c.parity = f.data[0] != 0
	case fieldGain:
		c.inGain, c.outGain = factor(f.data[0]), factor(f.data[1])
	case dv3k.FieldProductID:
		return append([]byte{f.id}, Product+"\x00"...)
	case dv3k.FieldVersion:
		return append([]byte{f.id}, Version+"\x00"...)
	case fieldGetCfg, fieldReadCfg:
		return []byte{f.id, 0, 0, 0}
	case fieldHalt:
		return nil
	case fieldCompand, fieldChannelFmt, fieldSpeechFmt:
		// Other forms of the data: only the usual one is there.
		for _, b := range f.data {
			if b != 0 {
				status = refused
			}
		}
	case fieldChannel0, fieldInit, fieldECMode, fieldDCMode, fieldLowPower,
		fieldDiscard, fieldDelayNUS, fieldDelayNNS:
		// Nothing here depends on them, or they only fine-tune the chip.
	default:
		status = refused
	}
	return []byte{f.id, status}
}

// channelData is the field with a coded frame.
func (c *Chip) channelData(f ambe2.Frame) []byte {
	out := []byte{fieldChannelData, byte(c.format.bits())}
	if c.format == noFEC {
		b := ambe2.Shuffle(f)
		return append(out, b[:]...)
	}
	b := ambe2.Protect(f)
	return append(out, b[:]...)
}

// frame is the coded frame in a field; silence if it cannot be read.
func (c *Chip) frame(f field) ambe2.Frame {
	n := int(f.data[0])
	if n != c.format.bits() {
		return ambe2.Silence
	}
	b := f.data[1:]
	if f.id == fieldSoftBits {
		// Two bits in a byte, each with how sure the receiver was of it. The
		// top bit of the four is the bit itself.
		hard := make([]byte, 9)
		for i := range n {
			hard[i/8] |= b[i/2] >> (7 - 4*(i%2)) & 1 << (7 - i%8)
		}
		b = hard
	}
	if c.format == noFEC {
		return ambe2.Unshuffle([7]byte(b))
	}
	out, ok := ambe2.Recover([9]byte(b))
	if !ok {
		return ambe2.Silence
	}
	return out
}

// samples reads the speech data field: 156 to 164 samples, made 160.
func samples(data []byte) *PCM {
	var pcm PCM
	b := data[1:]
	for i := range pcm {
		if len(b) >= 2 {
			pcm[i] = int16(binary.BigEndian.Uint16(b))
			b = b[2:]
		} else if i > 0 {
			pcm[i] = pcm[i-1]
		}
	}
	return &pcm
}

// speechData is the field with n samples.
func speechData(pcm *PCM, n int) []byte {
	if n < 156 || n > 164 {
		n = Samples
	}
	out := make([]byte, 0, 2+2*n)
	out = append(out, fieldSpeechData, byte(n))
	for i := range n {
		out = binary.BigEndian.AppendUint16(out, uint16(pcm[min(i, Samples-1)]))
	}
	return out
}

// factor is a gain in dB, from -90 to 90, as a factor.
func factor(db byte) float64 {
	return math.Pow(10, float64(max(-90, min(90, int8(db))))/20)
}

func (c *Chip) amplify(pcm *PCM, by float64) {
	if by == 1 {
		return
	}
	for i, v := range pcm {
		pcm[i] = int16(max(math.MinInt16, min(math.MaxInt16, math.Round(float64(v)*by))))
	}
}
