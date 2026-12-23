package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/w1jar/ambe-server/internal/dv3k"
	"github.com/w1jar/ambe-server/internal/emu"
)

var (
	rateP  = append([]byte{emu.FieldRateP}, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 0x48)
	encode = dv3k.New(dv3k.Speech, append([]byte{0, 160}, make([]byte, 320)...)...)
)

// rig is a server on an emulated chip.
type rig struct {
	t    *testing.T
	addr *net.UDPAddr
	chip *emu.Chip

	mu    sync.Mutex
	line  net.Conn // the chip's end of the open port
	away  bool
	opens int
}

func start(t *testing.T, idle time.Duration) *rig {
	t.Helper()
	t.Parallel()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, addr: conn.LocalAddr().(*net.UDPAddr), chip: &emu.Chip{}}
	s := &Server{Conn: conn, Open: r.open, Idle: idle, Retry: 20 * time.Millisecond, Log: log.New(io.Discard, "", 0)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Run does not end")
		}
	})
	r.until("the chip is set up", func() bool { return r.chip.Resets() == 1 })
	time.Sleep(20 * time.Millisecond) // the questions after the reset
	return r
}

func (r *rig) open() (io.ReadWriteCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.away {
		return nil, errors.New("no such device")
	}
	r.opens++
	a, b := net.Pipe()
	r.line = b
	go r.chip.Serve(b)
	return a, nil
}

func (r *rig) opened() int { r.mu.Lock(); defer r.mu.Unlock(); return r.opens }

func (r *rig) unplug() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.away = true
	r.line.Close()
}

func (r *rig) plug() { r.mu.Lock(); defer r.mu.Unlock(); r.away = false }

func (r *rig) until(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	r.t.Fatalf("waited in vain until %s", what)
}

type client struct {
	t *testing.T
	c *net.UDPConn
}

func (r *rig) client() *client {
	r.t.Helper()
	c, err := net.DialUDP("udp", nil, r.addr)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	return &client{r.t, c}
}

// ask sends p and returns the answer, nil if none comes.
func (c *client) ask(p []byte) []byte {
	c.t.Helper()
	if _, err := c.c.Write(p); err != nil {
		c.t.Fatal(err)
	}
	return c.next(150 * time.Millisecond)
}

func (c *client) next(wait time.Duration) []byte {
	buf := make([]byte, 2048)
	_ = c.c.SetReadDeadline(time.Now().Add(wait))
	n, err := c.c.Read(buf)
	if err != nil {
		return nil
	}
	return buf[:n]
}

func (c *client) setRate() {
	c.t.Helper()
	if a := c.ask(dv3k.New(dv3k.Control, rateP...)); !bytes.Equal(a, dv3k.New(dv3k.Control, emu.FieldRateP, 0)) {
		c.t.Fatalf("rate: % x", a)
	}
}

// coded is the rate the emulator coded a frame at; ok is false if none came.
func (c *client) coded() (rate byte, ok bool) {
	c.t.Helper()
	a := c.ask(encode)
	if a == nil {
		return 0, false
	}
	if len(a) != 15 || a[3] != dv3k.Channel {
		c.t.Fatalf("encode answered % x", a)
	}
	return a[6], true
}

func TestPassesPackets(t *testing.T) {
	r := start(t, time.Minute)
	c := r.client()
	// Parity is off without the client asking for it.
	if a := c.ask(dv3k.New(dv3k.Control, dv3k.FieldProductID)); !bytes.Equal(a, dv3k.New(dv3k.Control, append([]byte{dv3k.FieldProductID}, emu.Product+"\x00"...)...)) {
		t.Fatalf("product: %q", a)
	}
	c.setRate()
	if rate, ok := c.coded(); !ok || rate != 0x48 {
		t.Fatalf("encode: %x %v", rate, ok)
	}
	a := c.ask(dv3k.New(dv3k.Channel, 1, 72, 1, 2, 3, 4, 5, 6, 7, 8, 9))
	if len(a) != 326 || a[3] != dv3k.Speech {
		t.Fatalf("decode: % x", a)
	}
	if r.chip.Resets() != 1 {
		t.Errorf("%d resets: the first client found a chip just set up", r.chip.Resets())
	}
}

func TestTwoPacketsInOneDatagram(t *testing.T) {
	r := start(t, time.Minute)
	c := r.client()
	if a := c.ask(append(dv3k.New(dv3k.Control, rateP...), encode...)); len(a) != 6 {
		t.Fatalf("first answer: % x", a)
	}
	if a := c.next(time.Second); len(a) != 15 || a[6] != 0x48 {
		t.Fatalf("second answer: % x", a)
	}
}

func TestIgnoresOtherData(t *testing.T) {
	r := start(t, time.Minute)
	noise := r.client()
	for _, b := range [][]byte{[]byte("hello"), encode[:50], append(bytes.Clone(encode), 0), {0x61}} {
		if a := noise.ask(b); a != nil {
			t.Fatalf("% x answered % x", b, a)
		}
	}
	// It neither got the chip nor put it out of step.
	c := r.client()
	c.setRate()
}

func TestOneClientAtATime(t *testing.T) {
	const idle = 400 * time.Millisecond
	r := start(t, idle)
	a, b := r.client(), r.client()
	a.setRate()
	if _, ok := b.coded(); ok {
		t.Fatal("a second client got the chip while the first used it")
	}
	if rate, ok := a.coded(); !ok || rate != 0x48 {
		t.Fatalf("the first client lost the chip or its rate: %x %v", rate, ok)
	}
	time.Sleep(idle + 50*time.Millisecond)
	// The next client finds a chip that was reset, not the rate of the first.
	if rate, ok := b.coded(); !ok || rate != 0 {
		t.Fatalf("after the idle time: %x %v", rate, ok)
	}
	if r.chip.Resets() != 2 {
		t.Errorf("%d resets", r.chip.Resets())
	}
	if _, ok := a.coded(); ok {
		t.Error("the first client still has the chip")
	}
}

func TestQuietClientKeepsItsSettings(t *testing.T) {
	const idle = 50 * time.Millisecond
	r := start(t, idle)
	c := r.client()
	c.setRate()
	time.Sleep(4 * idle)
	if rate, ok := c.coded(); !ok || rate != 0x48 {
		t.Fatalf("after a pause: %x %v", rate, ok)
	}
}

func TestRestartedClientTakesOver(t *testing.T) {
	r := start(t, time.Minute)
	old, restarted := r.client(), r.client()
	reset := dv3k.New(dv3k.Control, dv3k.FieldReset)
	old.setRate()
	if a := restarted.ask(reset); a != nil {
		t.Fatalf("a reset took the chip from a client in the middle of a call: % x", a)
	}
	time.Sleep(takeoverQuiet)
	if a := restarted.ask(encode); a != nil {
		t.Fatalf("taken over without a reset: % x", a)
	}
	a := restarted.ask(reset)
	if id, _, ok := dv3k.ControlField(a); !ok || id != dv3k.FieldReady {
		t.Fatalf("reset: % x", a)
	}
	if r.chip.Resets() != 2 { // its own, not one more by the server
		t.Errorf("%d resets", r.chip.Resets())
	}
}

func TestUnplugged(t *testing.T) {
	r := start(t, time.Minute)
	c := r.client()
	c.setRate()
	r.unplug()
	if _, ok := c.coded(); ok {
		t.Fatal("an answer without a chip")
	}
	r.plug()
	r.until("the chip is set up again", func() bool { return r.chip.Resets() == 2 })
	time.Sleep(20 * time.Millisecond)
	c.setRate()
	if rate, ok := c.coded(); !ok || rate != 0x48 {
		t.Fatalf("after it came back: %x %v", rate, ok)
	}
}

func TestChipStopsAnswering(t *testing.T) {
	r := start(t, time.Minute)
	c := r.client()
	c.setRate()
	r.chip.Mute(true)
	stop := time.Now().Add(unansweredAfter + 500*time.Millisecond)
	for time.Now().Before(stop) {
		_, _ = c.c.Write(encode)
		time.Sleep(20 * time.Millisecond)
	}
	r.chip.Mute(false)
	r.until("the port is opened again", func() bool { return r.opened() >= 2 && r.chip.Resets() >= 2 })
	time.Sleep(50 * time.Millisecond)
	c.setRate()
}
