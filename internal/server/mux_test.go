package server

import (
	"bytes"
	"net/netip"
	"testing"
	"time"

	"github.com/w1jar/ambe-server/internal/dv3k"
	"github.com/w1jar/ambe-server/internal/emu"
)

// start3 is a server on one chip with three channels.
func start3(t *testing.T, split bool) *rig {
	r := start1(t, time.Minute)
	r.sticks = []*stick{{chip: emu.Chip{Three: true}}}
	r.stick = r.sticks[0]
	specs := r.specs()
	specs[0].Key, specs[0].Split = "three", split
	r.s.Apply(specs, time.Minute)
	r.untilReady(Channels)
	return r
}

func TestThreeChannels(t *testing.T) {
	r := start3(t, false)
	clients := []*client{r.client(), r.client(), r.client()}
	for n, c := range clients {
		c.setRate()
		rate := dv3k.New(dv3k.Control, dv3k.FieldRateT, byte(n+1))
		if a := c.ask(rate); !bytes.Equal(a, dv3k.New(dv3k.Control, dv3k.FieldRateT, 0)) {
			t.Fatalf("client %d: rate: % x", n, a)
		}
	}
	// Each has a rate of its own, and answers without a channel in them.
	for n, c := range clients {
		if rate, ok := c.coded(); !ok || rate != byte(n+1) {
			t.Errorf("client %d: encode: %x %v", n, rate, ok)
		}
		if a := c.ask(dv3k.New(dv3k.Channel, 1, 72, 1, 2, 3, 4, 5, 6, 7, 8, 9)); len(a) != 326 || a[3] != dv3k.Speech || a[6] != byte(n+1) {
			t.Errorf("client %d: decode: % x", n, a)
		}
	}
	if _, ok := r.client().coded(); ok {
		t.Error("a fourth client was served")
	}
	st, _ := r.s.Status()
	for n, e := range st {
		if len(st) != 3 || e.Channel != n+1 || e.Channels != 3 || e.Encoded != 1 || e.Decoded != 1 || !e.InUse {
			t.Errorf("status %d: %+v", n, e)
		}
	}
}

func TestResetOfOneChannel(t *testing.T) {
	r := start3(t, false)
	a, b := r.client(), r.client()
	a.setRate()
	b.setRate()
	resets, inits := r.chip.Resets(), r.chip.Inits(1)
	// As from a chip: ready, with parity until it is turned off.
	if got := b.ask(reset()); !bytes.Equal(got, dv3k.NewParity(dv3k.Control, dv3k.FieldReady)) {
		t.Fatalf("reset: % x", got)
	}
	if got := b.ask(dv3k.NewParity(dv3k.Control, dv3k.FieldProductID)); !bytes.Equal(got, dv3k.NewParity(dv3k.Control, append([]byte{dv3k.FieldProductID}, emu.Product3+"\x00"...)...)) {
		t.Fatalf("product: %q", got)
	}
	if got := b.ask(dv3k.NewParity(dv3k.Control, dv3k.FieldParityMode, 0)); !bytes.Equal(got, dv3k.New(dv3k.Control, dv3k.FieldParityMode, 0)) {
		t.Fatalf("parity: % x", got)
	}
	if rate, ok := b.coded(); !ok || rate != dv3k.RateTFEC {
		t.Errorf("its rate after the reset: %x %v", rate, ok)
	}
	if rate, ok := a.coded(); !ok || rate != 0x48 {
		t.Errorf("the other client: %x %v", rate, ok)
	}
	if r.chip.Resets() != resets || r.chip.Inits(1) != inits+1 {
		t.Errorf("%d resets more, %d inits more", r.chip.Resets()-resets, r.chip.Inits(1)-inits)
	}
}

func TestPortForEachChannel(t *testing.T) {
	r := start3(t, true)
	for n := range Channels {
		r.addr.Port += min(n, 1)
		c := r.client()
		c.setRate()
		if st, _ := r.s.Status(); st[n].Port != r.addr.Port || !st[n].InUse {
			t.Errorf("channel %d: %+v", n+1, st[n])
		}
	}
}

func TestThreeAtOnce(t *testing.T) {
	r := start3(t, false)
	// More would not fit in the socket's buffer: the kernel drops the rest.
	const frames = 40
	done := make(chan int, Channels)
	for range Channels {
		c := r.client()
		c.setRate()
		go func() {
			got := 0
			for range frames { // sent in one go
				_, _ = c.c.Write(encode)
			}
			for c.next(time.Second) != nil {
				if got++; got == frames {
					break
				}
			}
			done <- got
		}()
	}
	for range Channels {
		if got := <-done; got != frames {
			t.Errorf("%d answers to %d frames", got, frames)
		}
	}
}

func TestUnpluggedWithThree(t *testing.T) {
	r := start3(t, false)
	a, b := r.client(), r.client()
	a.setRate()
	b.setRate()
	r.unplug()
	r.plug()
	r.until("it is opened again", func() bool { return r.opened() == 2 })
	r.untilReady(Channels)
	b.setRate()
	if st, _ := r.s.Status(); !st[0].InUse || !st[1].InUse || st[2].InUse {
		t.Errorf("the clients are not where they were: %+v", st)
	}
}

func from(port uint16) netip.AddrPort {
	return netip.AddrPortFrom(netip.MustParseAddr("192.0.2.1"), port)
}

func TestMuxPaces(t *testing.T) {
	m, now := &mux{}, time.Now()
	for n := range Channels {
		m.take(n, datagram{from: from(uint16(n)), data: bytes.Repeat(encode, 4), change: true})
	}
	var order []byte
	send := func() (n int) {
		for {
			p, _ := m.step(now)
			if p == nil {
				return n
			}
			order = append(order, p[4])
			n++
		}
	}
	if n := send(); n != maxSent {
		t.Fatalf("%d packets at once", n)
	}
	for len(order) < 3*4 {
		ch := order[len(order)-maxSent]
		out, err := m.answer(dv3k.New(dv3k.Channel, append([]byte{ch, 1, 72}, make([]byte, 9)...)...))
		if err != nil || len(out) != 1 || out[0].to != from(uint16(ch-0x40)) || out[0].packet[4] != dv3k.FieldChannelData {
			t.Fatalf("%+v %v", out, err)
		}
		if n := send(); n != 1 {
			t.Fatalf("%d packets after an answer", n)
		}
	}
	if want := []byte("@AB@AB@AB@AB"); !bytes.Equal(order, want) { // 0x40 is '@'
		t.Errorf("order: %s", order)
	}
	// Lost answers do not stop it for good.
	m.take(0, datagram{from: from(0), data: encode})
	if n := send(); n != 0 {
		t.Fatal("sent too much")
	}
	now = now.Add(voiceLost)
	if n := send(); n != 1 {
		t.Error("nothing sent after packets were lost")
	}
}

func TestMuxNewClient(t *testing.T) {
	m, now := &mux{}, time.Now()
	m.take(1, datagram{from: from(1), data: append(bytes.Clone(encode), encode...), change: true})
	m.step(now)
	// The next one gets no answers of the first, and a channel set up anew.
	m.take(1, datagram{from: from(2), data: encode, change: true})
	var sent [][]byte
	for p, _ := m.step(now); p != nil; p, _ = m.step(now) {
		sent = append(sent, p)
	}
	if len(sent) != 2 || !bytes.Equal(sent[0], forChannel(1, dv3k.Control, restore)) || sent[1][3] != dv3k.Speech {
		t.Fatalf("% x", sent)
	}
	coded := dv3k.New(dv3k.Channel, append([]byte{0x41, 1, 72}, make([]byte, 9)...)...)
	if out, _ := m.answer(coded); len(out) != 1 || out[0].to != from(1) {
		t.Errorf("the first client's: %+v", out)
	}
	if out, _ := m.answer(dv3k.New(dv3k.Control, 0x41, 0, dv3k.FieldRateT, 0)); len(out) != 0 {
		t.Errorf("the server's own: %+v", out)
	}
	if out, _ := m.answer(coded); len(out) != 1 || out[0].to != from(2) {
		t.Errorf("the second client's: %+v", out)
	}
}

func TestMuxAnswers(t *testing.T) {
	m, now := &mux{info: map[byte][]byte{dv3k.FieldGetCfg: {1, 2, 3}}}, time.Now()
	ask := func(p []byte, chip ...byte) []byte {
		t.Helper()
		m.take(2, datagram{from: from(1), data: p})
		sent, out := m.step(now)
		if (sent != nil) != (chip != nil) {
			t.Fatalf("% x: sent % x", p, sent)
		}
		if sent != nil {
			var err error
			if out, err = m.answer(dv3k.New(dv3k.Control, chip...)); err != nil {
				t.Fatal(err)
			}
		}
		if len(out) != 1 || out[0].lane != 2 {
			t.Fatalf("% x: %+v", p, out)
		}
		return out[0].packet[4:]
	}
	gain := dv3k.New(dv3k.Control, dv3k.FieldGain, 3, 3)
	for name, chip := range map[string][]byte{
		"channel and status": {0x42, 0, dv3k.FieldGain, 0}, "channel": {0x42, dv3k.FieldGain, 0}, "neither": {dv3k.FieldGain, 0},
	} {
		if a := ask(gain, chip...); !bytes.Equal(a, []byte{dv3k.FieldGain, 0}) {
			t.Errorf("%s: % x", name, a)
		}
	}
	// A client that names channel 0 gets that back.
	if a := ask(dv3k.New(dv3k.Control, 0x40, dv3k.FieldGain, 3, 3), 0x42, 0, dv3k.FieldGain, 0); !bytes.Equal(a, []byte{0x40, 0, dv3k.FieldGain, 0}) {
		t.Errorf("% x", a)
	}
	if a := ask(dv3k.New(dv3k.Control, dv3k.FieldGetCfg)); !bytes.Equal(a, []byte{dv3k.FieldGetCfg, 1, 2, 3}) {
		t.Errorf("% x", a)
	}
	// This would stop the chip for all.
	if a := ask(dv3k.New(dv3k.Control, dv3k.FieldHalt)); !bytes.Equal(a, []byte{dv3k.FieldHalt, dv3k.Refused}) {
		t.Errorf("% x", a)
	}
	if _, err := m.answer(dv3k.NewParity(dv3k.Control, dv3k.FieldReady)); err == nil {
		t.Error("a reset of the chip was not noticed")
	}
}

func TestMuxDead(t *testing.T) {
	m, now := &mux{}, time.Now()
	for range 60 {
		m.take(0, datagram{from: from(1), data: encode})
		for p, _ := m.step(now); p != nil; p, _ = m.step(now) {
		}
		if m.dead(now) {
			return
		}
		now = now.Add(50 * time.Millisecond)
	}
	t.Error("not noticed in 3 s")
}
