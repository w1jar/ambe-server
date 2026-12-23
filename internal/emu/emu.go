// Package emu is a stand-in for an AMBE-3000 chip, for tests. It answers the
// chip's packets on a byte stream but codes no voice: the answers only show
// what was asked, and at which rate.
package emu

import (
	"io"
	"sync"

	"github.com/w1jar/ambe-server/internal/dv3k"
)

// Rate-setting control fields.
const (
	FieldRateT = 0x09
	FieldRateP = 0x0A
)

// Product is what the emulated chip calls itself.
const Product = "AMBE3000-EMU"

// Chip is an emulated chip. The zero value is one just powered on.
type Chip struct {
	mu     sync.Mutex
	resets int
	rate   byte // the last byte of the rate set, 0 after a reset
	parity bool
	mute   bool
}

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
	typ, body := p[3], p[4:]
	var out []byte
	switch typ {
	case dv3k.Control:
		switch id := body[0]; id {
		case dv3k.FieldReset, dv3k.FieldSoftReset:
			c.resets++
			c.rate, c.parity = 0, true
			out = []byte{dv3k.FieldReady}
		case dv3k.FieldProductID:
			out = append([]byte{id}, Product+"\x00"...)
		case dv3k.FieldVersion:
			out = append([]byte{id}, "V0.EMU\x00"...)
		case dv3k.FieldParityMode:
			c.parity = len(body) > 1 && body[1] != 0
			out = []byte{id, 0}
		case FieldRateT:
			if len(body) > 1 {
				c.rate = body[1]
			}
			out = []byte{id, 0}
		case FieldRateP:
			if len(body) > 12 {
				c.rate = body[12]
			}
			out = []byte{id, 0}
		default:
			out = []byte{id, 0}
		}
	case dv3k.Speech: // coded: 72 bits, the rate then the first samples
		typ = dv3k.Channel
		out = append([]byte{1, 72, c.rate}, make([]byte, 8)...)
		if len(body) > 2 {
			copy(out[3:], body[2:])
		}
	case dv3k.Channel: // decoded: 160 samples, the rate then the frame
		typ = dv3k.Speech
		out = append([]byte{0, 160, c.rate}, make([]byte, 319)...)
		if len(body) > 2 {
			copy(out[3:], body[2:])
		}
	}
	if c.parity {
		return dv3k.NewParity(typ, out...)
	}
	return dv3k.New(typ, out...)
}
