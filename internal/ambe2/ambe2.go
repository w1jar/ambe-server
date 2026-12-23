// Package ambe2 converts frames of the 2450 bps AMBE+2 half-rate vocoder (DMR,
// YSF, NXDN, P25 phase 2) between the forms programs carry them in.
//
// A frame holds 49 voice bits in four parts of 12, 12, 11 and 14 bits, the
// most important first. A Frame has them in that order, first bit in the top
// bit of the first byte; md380-emu uses this form.
package ambe2

import "math/bits"

// Frame is the 49 voice bits, in order. The last 7 bits are zero.
type Frame [7]byte

// Silence is a frame of silence.
var Silence = Frame{0xF8, 0x01, 0xA9, 0x9F, 0x8C, 0xE0, 0x80}

const (
	voiceBits = 49
	fecBits   = 72
)

// spread is where bit n of a frame of the given length goes when the frame is
// interleaved. The bits are written in columns of 18 and read out in rows.
func spread(length int) []int {
	at := make([]int, length)
	i := 0
	for row := range 18 {
		for n := row; n < length; n += 18 {
			at[n] = i
			i++
		}
	}
	return at
}

var spread49, spread72 = spread(voiceBits), spread(fecBits)

func bit(b []byte, i int) uint32 { return uint32(b[i/8]>>(7-i%8)) & 1 }

func set(b []byte, i int, v uint32) { b[i/8] |= byte(v&1) << (7 - i%8) }

// get reads n bits from the i-th on; with at, bit i is found at at[i].
func get(b []byte, at []int, i, n int) (v uint32) {
	for ; n > 0; i, n = i+1, n-1 {
		if at == nil {
			v = v<<1 | bit(b, i)
		} else {
			v = v<<1 | bit(b, at[i])
		}
	}
	return v
}

// put writes the low n bits of v to the i-th bit on.
func put(b []byte, at []int, i, n int, v uint32) {
	for n--; n >= 0; i, n = i+1, n-1 {
		if at == nil {
			set(b, i, v>>n)
		} else {
			set(b, at[i], v>>n)
		}
	}
}

// Protect is f as it is sent over the air by DMR, with error correction: 3600
// bps, the frame of the AMBE-3000's rate 33.
func Protect(f Frame) (out [9]byte) {
	a, b := get(f[:], nil, 0, 12), get(f[:], nil, 12, 12)
	put(out[:], spread72, 0, 24, golay24(a))
	put(out[:], spread72, 24, 23, golay23(b)^mask(a))
	put(out[:], spread72, 47, 25, get(f[:], nil, 24, 25))
	return out
}

// Recover undoes Protect and corrects bit errors. ok is false if there are
// too many of them.
func Recover(in [9]byte) (f Frame, ok bool) {
	c0 := get(in[:], spread72, 0, 24)
	a, ea := golay23Fix(c0 >> 1)
	if bits.OnesCount32(golay24(a)^c0) > 3 {
		return f, false // 4 errors: found, but not to be corrected
	}
	b, eb := golay23Fix(get(in[:], spread72, 24, 23) ^ mask(a))
	if ea+eb >= 6 {
		return f, false
	}
	put(f[:], nil, 0, 12, a)
	put(f[:], nil, 12, 12, b)
	put(f[:], nil, 24, 25, get(in[:], spread72, 47, 25))
	return f, true
}

// Shuffle is f in the bit order of the AMBE-3000's rate 34, 2450 bps without
// error correction.
func Shuffle(f Frame) (out [7]byte) {
	for i := range voiceBits {
		set(out[:], spread49[i], bit(f[:], i))
	}
	return out
}

// Unshuffle undoes Shuffle.
func Unshuffle(in [7]byte) (f Frame) {
	for i := range voiceBits {
		set(f[:], i, bit(in[:], spread49[i]))
	}
	return f
}

// mask is what the second code word is scrambled with: a pseudo-random
// sequence that starts from the voice bits of the first.
func mask(a uint32) (m uint32) {
	r := a << 4
	for range 23 {
		r = (173*r + 13849) & 0xFFFF
		m = m<<1 | r>>15
	}
	return m
}

// golayPoly is the generator of the (23,12) Golay code.
const golayPoly = 0xC75

// remainder is the 11-bit remainder of a 23-bit word divided by golayPoly.
func remainder(w uint32) uint32 {
	for i := 22; i >= 11; i-- {
		if w>>i&1 != 0 {
			w ^= golayPoly << (i - 11)
		}
	}
	return w
}

func golay23(data uint32) uint32 { return data<<11 | remainder(data<<11) }

// golay24 is golay23 with a bit that makes the number of ones even.
func golay24(data uint32) uint32 {
	w := golay23(data)
	return w<<1 | uint32(bits.OnesCount32(w)&1)
}

// golayErrors is the errors by the remainder they leave. The code is perfect:
// each of the 2048 remainders belongs to one pattern of at most 3 errors.
var golayErrors = func() (t [1 << 11]uint32) {
	for i := range 23 {
		for j := range i + 1 {
			for k := range j + 1 {
				// Equal positions stand for fewer errors.
				e := uint32(1)<<i | 1<<j | 1<<k
				t[remainder(e)] = e
			}
		}
	}
	return t
}()

// golay23Fix is the data of the code word nearest to w, and how many bits of
// w were wrong.
func golay23Fix(w uint32) (data uint32, errors int) {
	e := golayErrors[remainder(w)]
	return (w ^ e) >> 11, bits.OnesCount32(e)
}
