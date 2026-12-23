package dv3k

import (
	"bytes"
	"testing"
)

func TestBuild(t *testing.T) {
	for _, c := range []struct {
		name      string
		got, want []byte
	}{
		{"reset", New(Control, FieldReset), []byte{0x61, 0, 1, 0, 0x33}},
		{"parity off", NewParity(Control, FieldParityMode, 0), []byte{0x61, 0, 4, 0, 0x3F, 0, 0x2F, 0x14}},
	} {
		if !bytes.Equal(c.got, c.want) {
			t.Errorf("%s: % x, want % x", c.name, c.got, c.want)
		}
	}
}

func TestWhole(t *testing.T) {
	a, b := New(Control, FieldReset), New(Speech, make([]byte, 322)...)
	for _, c := range []struct {
		name string
		in   []byte
		want bool
	}{
		{"one", a, true},
		{"two", append(bytes.Clone(a), b...), true},
		{"empty", nil, false},
		{"cut short", b[:100], false},
		{"header only", a[:3], false},
		{"trailing byte", append(bytes.Clone(a), 0), false},
		{"no fields", []byte{0x61, 0, 0, 0}, false},
		{"unknown type", []byte{0x61, 0, 1, 9, 0x33}, false},
		{"too long", New(Speech, make([]byte, MaxFields+1)...), false},
		{"text", []byte("hello"), false},
	} {
		if got := Whole(c.in); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestIsReset(t *testing.T) {
	if !IsReset(New(Control, FieldReset)) || !IsReset(NewParity(Control, FieldSoftReset, 5, 0, 0, 15, 0, 0)) {
		t.Error("a reset is not seen as one")
	}
	if IsReset(New(Control, FieldProductID)) || IsReset(New(Speech, FieldReset)) || IsReset(nil) {
		t.Error("another packet is seen as a reset")
	}
}

func TestSplitter(t *testing.T) {
	a, b := New(Control, FieldReady), New(Channel, 1, 72, 0x61, 0x61, 3, 4, 5, 6, 7, 8, 9)
	stream := append([]byte{0, 0, 0x61, 0xFF, 0xFF}, a...)
	stream = append(append(stream, 7, 7), b...)
	for step := 1; step <= len(stream); step++ {
		var s Splitter
		var got [][]byte
		for i := 0; i < len(stream); i += step {
			got = append(got, s.Feed(stream[i:min(i+step, len(stream))])...)
		}
		if len(got) != 2 || !bytes.Equal(got[0], a) || !bytes.Equal(got[1], b) || s.Partial() {
			t.Fatalf("step %d: % x", step, got)
		}
	}
}

func TestSplitterDiscard(t *testing.T) {
	// A header that promises more than ever comes hides a good packet.
	var s Splitter
	a := New(Control, FieldReady)
	if got := s.Feed(append([]byte{0x61, 1, 0, 2}, a...)); got != nil || !s.Partial() {
		t.Fatalf("% x", got)
	}
	if got := s.Discard(); len(got) != 1 || !bytes.Equal(got[0], a) {
		t.Fatalf("% x", got)
	}
}
