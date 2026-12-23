// Package emu is a stand-in for an AMBE-3000 chip, for tests. It answers the
// chip's packets on a byte stream but codes no voice: the answers only show
// what was asked, and at which rate.
package emu

import (
	"io"
	"sync"

	"github.com/w1jar/ambe-server/internal/dv3k"
)

// What the emulated chips call themselves: the one with one channel, and the
// one with three.
const (
	Product  = "AMBE3000-EMU"
	Product3 = "AMBE3003-EMU"
)

// Chip is an emulated chip. The zero value is one just powered on.
type Chip struct {
	// Three makes it a chip with three channels.
	Three bool

	mu     sync.Mutex
	resets int
	rates  [3]byte // the last byte of each channel's rate, 0 after a reset
	inits  [3]int  // how often each channel was told to forget its voice
	parity bool
	mute   bool
}

// Inits is how often a channel was told to forget the voice so far.
func (c *Chip) Inits(channel int) int { c.mu.Lock(); defer c.mu.Unlock(); return c.inits[channel] }

// Resets is how often the chip was reset.
func (c *Chip) Resets() int { c.mu.Lock(); defer c.mu.Unlock(); return c.resets }

// Mute makes the chip take packets without answering, or answer again.
func (c *Chip) Mute(on bool) { c.mu.Lock(); defer c.mu.Unlock(); c.mute = on }

// Serve answers the packets read from rw until reading or writing fails.
func (c *Chip) Serve(rw io.ReadWriter) error {
	var s dv3k.Splitter
	buf := make([]byte, 1024)
	for {
		n, err := rw.Read(buf)
		if err != nil {
			return err
		}
		for _, p := range s.Feed(buf[:n]) {
			if a := c.answer(p); a != nil {
				if _, err := rw.Write(a); err != nil {
					return err
				}
			}
		}
	}
}

func (c *Chip) answer(p []byte) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mute {
		return nil
	}
	fields, ok := dv3k.Parse(p)
	if !ok || len(fields) == 0 {
		return nil
	}
	typ, channel := p[3], 0
	var out []byte
	if id := fields[0].ID; id == dv3k.FieldChannel0 || c.Three && id > dv3k.FieldChannel0 && id < dv3k.FieldChannel0+3 {
		channel = int(id - dv3k.FieldChannel0)
		fields = fields[1:]
		if typ == dv3k.Control {
			out = []byte{id, 0}
		}
	}
	switch typ {
	case dv3k.Control:
		for _, f := range fields {
			switch f.ID {
			case dv3k.FieldReset, dv3k.FieldSoftReset:
				c.resets++
				c.rates, c.parity = [3]byte{}, true
				out = append(out, dv3k.FieldReady)
				continue
			case dv3k.FieldProductID:
				name := Product
				if c.Three {
					name = Product3
				}
				out = append(append(out, f.ID), name+"\x00"...)
				continue
			case dv3k.FieldVersion:
				out = append(append(out, f.ID), "V0.EMU\x00"...)
				continue
			case dv3k.FieldGetCfg, dv3k.FieldReadCfg:
				out = append(out, f.ID, 1, 2, 3)
				continue
			case dv3k.FieldParityMode:
				c.parity = f.Data[0] != 0
			case dv3k.FieldInit:
				c.inits[channel]++
			case dv3k.FieldRateT, dv3k.FieldRateP:
				c.rates[channel] = f.Data[len(f.Data)-1]
			}
			out = append(out, f.ID, 0)
		}
	case dv3k.Speech: // coded: 72 bits, the rate then the first samples
		typ = dv3k.Channel
		out = append([]byte{dv3k.FieldChannelData, 72, c.rates[channel]}, make([]byte, 8)...)
		copy(out[3:], fields[0].Data[1:])
	case dv3k.Channel: // decoded: 160 samples, the rate then the frame
		typ = dv3k.Speech
		out = append([]byte{dv3k.FieldSpeechData, 160, c.rates[channel]}, make([]byte, 319)...)
		copy(out[3:], fields[0].Data[1:])
	}
	if c.Three && typ != dv3k.Control {
		out = append([]byte{dv3k.FieldChannel0 + byte(channel)}, out...)
	}
	if c.parity {
		return dv3k.NewParity(typ, out...)
	}
	return dv3k.New(typ, out...)
}
