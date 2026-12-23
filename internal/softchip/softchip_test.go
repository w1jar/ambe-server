package softchip

import (
	"bytes"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/w1jar/ambe-server/internal/ambe2"
	"github.com/w1jar/ambe-server/internal/dv3k"
)

// vocoder codes the first samples of a frame and nothing else.
type vocoder struct {
	fail   error
	closed bool
	over   chan struct{}
	voice  []ambe2.Frame // decoded
}

func (v *vocoder) Encode(pcm *PCM) (f ambe2.Frame, err error) {
	for i := range 6 {
		f[i] = byte(pcm[i])
	}
	return f, v.fail
}

func (v *vocoder) Decode(f ambe2.Frame) (*PCM, error) {
	v.voice = append(v.voice, f)
	var pcm PCM
	for i, b := range f {
		pcm[i] = int16(b)
	}
	return &pcm, v.fail
}

func (v *vocoder) Close() error          { v.closed = true; return nil }
func (v *vocoder) Over() <-chan struct{} { return v.over }
func (v *vocoder) Err() error            { return v.fail }

type rig struct {
	t *testing.T
	v *vocoder
	c *Chip
}

func start(t *testing.T) *rig {
	v := &vocoder{}
	r := &rig{t, v, New(v)}
	t.Cleanup(func() { r.c.Close() })
	r.want([]byte{dv3k.FieldParityMode, 0}, dv3k.NewParity(dv3k.Control, dv3k.FieldParityMode, 0))
	return r
}

func (r *rig) ask(p []byte) []byte {
	r.t.Helper()
	if _, err := r.c.Write(p); err != nil {
		r.t.Fatal(err)
	}
	got := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 1024)
		n, _ := r.c.Read(buf)
		got <- buf[:n]
	}()
	select {
	case b := <-got:
		return b
	case <-time.After(time.Second):
		r.t.Fatalf("no answer to % x", p)
		return nil
	}
}

// want asks with a control packet p and expects its answer to have the
// fields.
func (r *rig) want(fields, p []byte) {
	r.t.Helper()
	if a := r.ask(p); !bytes.Equal(a, dv3k.New(dv3k.Control, fields...)) {
		r.t.Fatalf("% x answered % x, want the fields % x", p, a, fields)
	}
}

func speech(first ...int16) []byte {
	var pcm PCM
	copy(pcm[:], first)
	return dv3k.New(dv3k.Speech, speechData(&pcm, Samples)...)
}

var voice = ambe2.Frame{1, 2, 3, 4, 5, 6, 0}

func TestControl(t *testing.T) {
	r := start(t)
	r.want(append([]byte{dv3k.FieldProductID}, Product+"\x00"...), dv3k.New(dv3k.Control, dv3k.FieldProductID))
	// Several fields at once, as DVSI's own programs send them.
	r.want([]byte{dv3k.FieldChannel0, 0, dv3k.FieldRateT, 0, dv3k.FieldInit, 0},
		dv3k.New(dv3k.Control, dv3k.FieldChannel0, dv3k.FieldRateT, 33, dv3k.FieldInit, 3))
	r.want([]byte{0x77, 1}, dv3k.New(dv3k.Control, 0x77, 1, 2, 3))
	// After a reset, parity is on until it is turned off.
	if a := r.ask(dv3k.New(dv3k.Control, dv3k.FieldReset)); !bytes.Equal(a, dv3k.NewParity(dv3k.Control, dv3k.FieldReady)) {
		t.Fatalf("reset: % x", a)
	}
}

func TestVoice(t *testing.T) {
	r := start(t)
	fecVoice, plainVoice := ambe2.Protect(voice), ambe2.Shuffle(voice)
	for _, c := range []struct {
		name string
		rate []byte
		data []byte
	}{
		{"after a reset", nil, append([]byte{1, 72}, fecVoice[:]...)},
		{"rate 34", []byte{dv3k.FieldRateT, 34}, append([]byte{1, 49}, plainVoice[:]...)},
		{"rate 33", []byte{dv3k.FieldRateT, 33}, append([]byte{1, 72}, fecVoice[:]...)},
		{"2450", append([]byte{dv3k.FieldRateP}, dv3k.RateNoFEC[:]...), append([]byte{1, 49}, plainVoice[:]...)},
		{"3600", append([]byte{dv3k.FieldRateP}, dv3k.RateFEC[:]...), append([]byte{1, 72}, fecVoice[:]...)},
	} {
		if c.rate != nil {
			r.want([]byte{c.rate[0], 0}, dv3k.New(dv3k.Control, c.rate...))
		}
		if a := r.ask(speech(1, 2, 3, 4, 5, 6)); !bytes.Equal(a, dv3k.New(dv3k.Channel, c.data...)) {
			t.Errorf("%s: encoded % x", c.name, a)
		}
		a := r.ask(dv3k.New(dv3k.Channel, c.data...))
		if len(a) != 4+322 || a[3] != dv3k.Speech || a[5] != 160 || a[7] != 1 || a[9] != 2 {
			t.Errorf("%s: decoded % x", c.name, a)
		}
		// The same with 4 bits for each.
		soft := []byte{dv3k.FieldSoftBits, c.data[1]}
		for i := range int(c.data[1]) {
			n := byte(3)
			if c.data[2+i/8]>>(7-i%8)&1 != 0 {
				n = 12
			}
			if i%2 == 0 {
				soft = append(soft, n<<4)
			} else {
				soft[len(soft)-1] |= n
			}
		}
		r.ask(dv3k.New(dv3k.Channel, soft...))
		if n := len(r.v.voice); r.v.voice[n-1] != voice || r.v.voice[n-2] != voice {
			t.Errorf("%s: the vocoder got % x", c.name, r.v.voice[n-2:])
		}
	}
}

func TestOddFrames(t *testing.T) {
	r := start(t)
	for name, fields := range map[string][]byte{
		"no data":              {dv3k.FieldCMode, 0, 4},
		"another rate's frame": append([]byte{1, 49}, make([]byte, 7)...),
		"noise":                append([]byte{1, 72}, 0x12, 0x9A, 0x55, 0xE1, 0x07, 0x3C, 0xF0, 0x81, 0x6E),
	} {
		r.v.voice = nil
		r.ask(dv3k.New(dv3k.Channel, fields...))
		if !slices.Equal(r.v.voice, []ambe2.Frame{ambe2.Silence}) {
			t.Errorf("%s: decoded % x, want silence", name, r.v.voice)
		}
	}
	v := ambe2.Protect(voice)
	if a := r.ask(dv3k.New(dv3k.Channel, append(append([]byte{dv3k.FieldChannel0, 1, 72}, v[:]...), dv3k.FieldSamples, 164)...)); len(a) != 4+2+328 {
		t.Errorf("164 samples: % x", a)
	}
}

func TestOtherRatesAreMute(t *testing.T) {
	r := start(t)
	r.want([]byte{dv3k.FieldRateP, 1}, dv3k.New(dv3k.Control, append([]byte{dv3k.FieldRateP}, dv3k.RateDStar[:]...)...))
	// Neither is answered: what comes next is the answer to the control packet.
	if _, err := r.c.Write(append(speech(1), dv3k.New(dv3k.Channel, 1, 72, 1, 2, 3, 4, 5, 6, 7, 8, 9)...)); err != nil {
		t.Fatal(err)
	}
	r.want([]byte{dv3k.FieldRateT, 0}, dv3k.New(dv3k.Control, dv3k.FieldRateT, 33))
	if len(r.v.voice) != 0 {
		t.Error("D-Star voice was decoded")
	}
}

func TestParity(t *testing.T) {
	r := start(t)
	p := dv3k.NewParity(dv3k.Speech, speechData(&PCM{}, Samples)...)
	if a := r.ask(p); a[3] != dv3k.Channel {
		t.Errorf("% x", a)
	}
	bad := bytes.Clone(p)
	bad[10] ^= 1
	if _, err := r.c.Write(bad); err != nil {
		t.Fatal(err)
	}
	r.want([]byte{dv3k.FieldInit, 0}, dv3k.New(dv3k.Control, dv3k.FieldInit, 1)) // and no answer to the bad one
}

func TestGain(t *testing.T) {
	r := start(t)
	r.want([]byte{dv3k.FieldGain, 0}, dv3k.New(dv3k.Control, dv3k.FieldGain, 20, 0xEC)) // +20 dB, -20 dB
	a := r.ask(speech(1, 2, 3))
	want := ambe2.Protect(ambe2.Frame{10, 20, 30})
	if !bytes.Equal(a[6:], want[:]) {
		t.Errorf("% x", a)
	}
	v := ambe2.Protect(ambe2.Frame{100, 200, 50})
	if a := r.ask(dv3k.New(dv3k.Channel, append([]byte{1, 72}, v[:]...)...)); a[7] != 10 || a[9] != 20 || a[11] != 5 {
		t.Errorf("% x", a[:12])
	}
}

func TestVocoderFails(t *testing.T) {
	r := start(t)
	r.v.fail = errors.New("gone")
	if _, err := r.c.Write(speech(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.c.Read(make([]byte, 10)); err == nil || err.Error() != "gone" {
		t.Errorf("%v", err)
	}
	r.c.Close()
	if !r.v.closed {
		t.Error("the vocoder is still open")
	}
}

// Nobody has to ask for anything to learn that the vocoder is gone.
func TestVocoderEnds(t *testing.T) {
	v := &vocoder{over: make(chan struct{}), fail: errors.New("gone")}
	c := New(v)
	defer c.Close()
	close(v.over)
	if _, err := c.Read(make([]byte, 10)); err == nil || err.Error() != "gone" {
		t.Errorf("%v", err)
	}
}

func FuzzPackets(f *testing.F) {
	f.Add(speech(1))
	f.Add(dv3k.New(dv3k.Control, dv3k.FieldRateT))
	f.Add(dv3k.New(dv3k.Channel, 1, 255, 1))
	f.Add(dv3k.New(dv3k.Channel, dv3k.FieldSoftBits, 72, 1))
	c := &Chip{vocoder: &vocoder{}}
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) < 5 || !dv3k.Whole(b) {
			return
		}
		if len(b) != 4+int(b[1])<<8+int(b[2]) {
			return
		}
		if _, _, err := c.answer(b); err != nil {
			t.Fatal(err)
		}
	})
}
