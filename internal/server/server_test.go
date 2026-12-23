package server

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/w1jar/ambe-server/internal/dv3k"
	"github.com/w1jar/ambe-server/internal/emu"
)

var (
	rateP  = append([]byte{dv3k.FieldRateP}, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 0x48)
	encode = dv3k.New(dv3k.Speech, append([]byte{0, 160}, make([]byte, 320)...)...)
)

// stick is an emulated chip that can be unplugged.
type stick struct {
	chip emu.Chip

	mu    sync.Mutex
	line  net.Conn // the chip's end of the open port
	away  bool
	opens int
	last  int // the last attempt
}

// rig is a server on emulated chips, all on one port.
type rig struct {
	t *testing.T
	*stick
	sticks []*stick
	s      *Server
	addr   *net.UDPAddr
}

func start1(t *testing.T, idle time.Duration) *rig { return startN(t, idle, 1) }

func startN(t *testing.T, idle time.Duration, n int) *rig {
	t.Helper()
	t.Parallel()
	r := &rig{t: t, addr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: freePort(t)}}
	for range n {
		r.sticks = append(r.sticks, &stick{})
	}
	r.stick = r.sticks[0]
	r.s = &Server{Bind: netip.MustParseAddr("127.0.0.1"), Retry: 20 * time.Millisecond, Log: log.New(io.Discard, "", 0)}
	r.s.Apply(r.specs(), idle)
	t.Cleanup(func() {
		done := make(chan bool)
		go func() { r.s.Apply(nil, idle); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("the server does not end")
		}
	})
	r.untilReady(n)
	return r
}

func (r *rig) specs() (out []Spec) {
	for i, k := range r.sticks {
		name := string(rune('A' + i))
		out = append(out, Spec{Name: name, Key: name, Port: r.addr.Port, Open: k.open})
	}
	return out
}

func (r *rig) untilReady(n int) {
	r.t.Helper()
	r.until("the encoders are ready", func() bool {
		got := 0
		all, _ := r.s.Status()
		for _, e := range all {
			if e.Ready {
				got++
			}
		}
		return got == n
	})
}

func freePort(t *testing.T) int {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func (r *stick) open(attempt int) (io.ReadWriteCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last = attempt
	if r.away {
		return nil, errors.New("no such device")
	}
	r.opens++
	a, b := net.Pipe()
	r.line = b
	go r.chip.Serve(b)
	return a, nil
}

func (r *stick) opened() int { r.mu.Lock(); defer r.mu.Unlock(); return r.opens }

func (r *stick) unplug() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.away = true
	r.line.Close()
}

func (r *stick) plug() { r.mu.Lock(); defer r.mu.Unlock(); r.away = false }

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
	if a := c.ask(dv3k.New(dv3k.Control, rateP...)); !bytes.Equal(a, dv3k.New(dv3k.Control, dv3k.FieldRateP, 0)) {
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
	r := start1(t, time.Minute)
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
	r := start1(t, time.Minute)
	c := r.client()
	if a := c.ask(append(dv3k.New(dv3k.Control, rateP...), encode...)); len(a) != 6 {
		t.Fatalf("first answer: % x", a)
	}
	if a := c.next(time.Second); len(a) != 15 || a[6] != 0x48 {
		t.Fatalf("second answer: % x", a)
	}
}

func TestIgnoresOtherData(t *testing.T) {
	r := start1(t, time.Minute)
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
	r := start1(t, idle)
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
	r := start1(t, idle)
	c := r.client()
	c.setRate()
	time.Sleep(4 * idle)
	if rate, ok := c.coded(); !ok || rate != 0x48 {
		t.Fatalf("after a pause: %x %v", rate, ok)
	}
}

func TestRestartedClientTakesOver(t *testing.T) {
	r := start1(t, time.Minute)
	old, restarted := r.client(), r.client()
	reset := reset()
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
	r := start1(t, time.Minute)
	c := r.client()
	c.setRate()
	r.unplug()
	if _, ok := c.coded(); ok {
		t.Fatal("an answer without a chip")
	}
	r.plug()
	r.untilReady(1)
	c.setRate()
	if rate, ok := c.coded(); !ok || rate != 0x48 {
		t.Fatalf("after it came back: %x %v", rate, ok)
	}
}

func TestChipStopsAnswering(t *testing.T) {
	r := start1(t, time.Minute)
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

func reset() []byte { return dv3k.New(dv3k.Control, dv3k.FieldReset) }

func TestPoolGivesEachClientItsOwn(t *testing.T) {
	const idle = 400 * time.Millisecond
	r := startN(t, idle, 2)
	a, b, c := r.client(), r.client(), r.client()
	a.setRate()
	if rate, ok := b.coded(); !ok || rate != 0 {
		t.Fatalf("the second client: %x %v", rate, ok)
	}
	if rate, ok := a.coded(); !ok || rate != 0x48 {
		t.Fatalf("the first client: %x %v", rate, ok)
	}
	if _, ok := c.coded(); ok {
		t.Fatal("a third client got one of two encoders")
	}
	st, dropped := r.s.Status()
	if len(st) != 2 || st[0].Encoded != 1 || st[1].Encoded != 1 || !st[0].InUse || !st[1].InUse || dropped != 1 {
		t.Errorf("status: %+v, %d dropped", st, dropped)
	}
	// The one that has been quiet for the longest time goes first.
	time.Sleep(idle / 2)
	b.coded()
	time.Sleep(idle/2 + 50*time.Millisecond)
	if _, ok := c.coded(); !ok {
		t.Fatal("no encoder after the idle time")
	}
	if _, ok := b.coded(); !ok {
		t.Error("the client that was not quiet lost its encoder")
	}
}

func TestPoolMovesAClient(t *testing.T) {
	r := startN(t, time.Minute, 2)
	c := r.client()
	c.setRate()
	r.sticks[0].unplug()
	r.untilReady(1)
	if _, ok := c.coded(); ok {
		t.Fatal("moved to an encoder that does not have its settings")
	}
	if a := c.ask(reset()); len(a) == 0 {
		t.Fatal("not moved with a reset")
	}
	if r.sticks[1].chip.Resets() != 2 {
		t.Error("the other chip was not used")
	}
}

func TestApplyLeavesTheRestAlone(t *testing.T) {
	r := startN(t, time.Minute, 2)
	a, b := r.client(), r.client()
	a.setRate()
	b.setRate()
	// The first goes, the second gets another name, a third comes.
	third := &stick{}
	specs := r.specs()[1:]
	specs[0].Name = "renamed"
	specs = append(specs, Spec{Name: "C", Key: "C", Port: freePort(t), Open: third.open})
	r.s.Apply(specs, time.Minute)
	r.untilReady(2)
	if rate, ok := b.coded(); !ok || rate != 0x48 {
		t.Fatalf("the client of the one that stays: %x %v", rate, ok)
	}
	if n := r.sticks[1].opened(); n != 1 {
		t.Errorf("it was opened %d times", n)
	}
	if _, ok := a.coded(); ok {
		t.Error("the one that went still answers")
	}
	st, _ := r.s.Status()
	names := []string{st[0].Name, st[1].Name}
	if !slices.Equal(names, []string{"renamed", "C"}) {
		t.Errorf("%q", names)
	}
}

func TestPortInUse(t *testing.T) {
	r := startN(t, time.Minute, 1)
	taken, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	specs := r.specs()
	specs[0].Port = taken.LocalAddr().(*net.UDPAddr).Port
	r.s.Apply(specs, time.Minute)
	r.until("the status says so", func() bool { st, _ := r.s.Status(); return st[0].Problem != "" && !st[0].Ready })
	taken.Close()
	r.untilReady(1)
}

func TestAttempts(t *testing.T) {
	r := startN(t, time.Minute, 1)
	r.unplug()
	last := func() int { r.mu.Lock(); defer r.mu.Unlock(); return r.last }
	r.until("it has tried a few times", func() bool { return last() >= 3 })
	r.plug()
	r.untilReady(1)
	r.unplug()
	r.until("the count starts again", func() bool { return last() <= 1 })
}

func TestRateInStatus(t *testing.T) {
	r := startN(t, time.Minute, 1)
	c := r.client()
	c.ask(dv3k.New(dv3k.Control, dv3k.FieldRateT, 33))
	if st, _ := r.s.Status(); st[0].Rate == "" || st[0].Refused {
		t.Errorf("%+v", st[0])
	}
	c.ask(reset())
	if st, _ := r.s.Status(); st[0].Rate != "" {
		t.Errorf("after a reset: %+v", st[0])
	}
}
