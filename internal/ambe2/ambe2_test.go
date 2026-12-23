package ambe2

import (
	"math/rand/v2"
	"testing"
)

func random(r *rand.Rand) (f Frame) {
	for i := range f {
		f[i] = byte(r.Uint32())
	}
	f[6] &= 0x80
	return f
}

func TestSilence(t *testing.T) {
	// The silence frame DMR radios send.
	want := [9]byte{0xB9, 0xE8, 0x81, 0x52, 0x61, 0x73, 0x00, 0x2A, 0x6B}
	if got := Protect(Silence); got != want {
		t.Errorf("% x, want % x", got, want)
	}
}

func TestShuffleOrder(t *testing.T) {
	// Where the chip puts the voice bits of its rate without error correction.
	want := []int{0, 3, 6, 9, 12, 15, 18, 21, 24, 27, 30, 33, 36, 39, 41, 43, 45, 47,
		1, 4, 7, 10, 13, 16, 19, 22, 25, 28, 31, 34, 37, 40, 42, 44, 46, 48,
		2, 5, 8, 11, 14, 17, 20, 23, 26, 29, 32, 35, 38}
	for i, at := range spread49 {
		if at != want[i] {
			t.Fatalf("bit %d at %d, want %d", i, at, want[i])
		}
	}
}

func TestThereAndBack(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		f := random(r)
		if got := Unshuffle(Shuffle(f)); got != f {
			t.Fatalf("shuffle: % x became % x", f, got)
		}
		p := Protect(f)
		// Up to 2 errors in each code word are corrected; the last part of
		// the frame has no protection.
		for range r.IntN(3) {
			i := spread72[r.IntN(24)]
			p[i/8] ^= 0x80 >> (i % 8)
		}
		for range r.IntN(3) {
			i := spread72[24+r.IntN(23)]
			p[i/8] ^= 0x80 >> (i % 8)
		}
		if got, ok := Recover(p); !ok || got != f {
			t.Fatalf("protect: % x became % x (%v)", f, got, ok)
		}
	}
}

func TestNoise(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	bad := 0
	for range 1000 {
		var p [9]byte
		for i := range p {
			p[i] = byte(r.Uint32())
		}
		if _, ok := Recover(p); !ok {
			bad++
		}
	}
	if bad < 400 {
		t.Errorf("only %d of 1000 frames of noise were refused", bad)
	}
}
