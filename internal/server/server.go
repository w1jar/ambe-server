// Package server puts an AMBE-3000 chip on a byte stream (a serial port) on
// the network: each UDP datagram from a client goes to the chip, and each
// packet of the chip goes to the client in a datagram of its own.
//
// The chip has one encoder and one decoder and keeps state from frame to
// frame, so one client uses it at a time. The others are ignored until it
// has been quiet for a while.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/w1jar/ambe-server/internal/dv3k"
)

const (
	// takeoverQuiet is how long the client must have been quiet before a
	// reset from another port of its address takes the chip over: that is
	// the same program after a restart, or after it opened its link again.
	takeoverQuiet = 200 * time.Millisecond

	// A chip that has left this many packets unanswered for this long has
	// stopped working.
	maxUnanswered   = 50
	unansweredAfter = 2 * time.Second

	// partialWait is how long the rest of a packet from the chip may take.
	partialWait = 250 * time.Millisecond

	resetWait   = 1500 * time.Millisecond
	controlWait = 500 * time.Millisecond
	writeWait   = time.Second

	// syncZeros is longer than any packet: it ends one that the chip is
	// still waiting to see the end of. The chip skips zeros between packets.
	syncZeros = dv3k.MaxFields + 8

	dropLogEvery = 10 * time.Second
)

// Server is one chip on one UDP socket.
type Server struct {
	Conn *net.UDPConn
	// Open opens the port the chip is on. It is called again whenever the
	// port or the chip has failed.
	Open func() (io.ReadWriteCloser, error)
	// Idle is how long a client must be quiet before another one gets the
	// chip.
	Idle time.Duration
	// Retry is the gap between attempts to open the port and set up the chip.
	Retry time.Duration
	Log   *log.Logger

	in chan datagram

	client netip.AddrPort // who has the chip; the zero value is nobody
	last   time.Time      // when its last packet came
	fresh  bool           // nobody has used the chip since it was set up

	unanswered int       // packets to the chip since its last answer
	waiting    time.Time // when the first of them was sent

	dropped  int
	dropFrom netip.AddrPort
	dropLog  time.Time
}

type datagram struct {
	from netip.AddrPort
	data []byte
	at   time.Time
}

// Run serves until ctx ends (it then returns nil) or the socket fails. It
// closes the socket.
func (s *Server) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	defer s.Conn.Close()
	s.in = make(chan datagram, 64)
	go func() { cancel(s.receive(ctx)) }()
	defer context.AfterFunc(ctx, func() { s.Conn.Close() })()

	var lastErr string
	for ctx.Err() == nil {
		err := s.session(ctx, func() { lastErr = "" })
		if ctx.Err() != nil {
			break
		}
		// The same failure on every attempt is logged once.
		if msg := err.Error(); msg != lastErr {
			s.Log.Printf("%s; trying again every %s", msg, s.Retry)
			lastErr = msg
		}
		select {
		case <-ctx.Done():
		case <-time.After(s.Retry):
		}
	}
	if err := context.Cause(ctx); !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// receive reads datagrams into s.in. When nobody takes them (the chip is
// away) it drops them.
func (s *Server) receive(ctx context.Context) error {
	buf := make([]byte, 4096)
	for {
		n, from, err := s.Conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("receive: %w", err)
		}
		d := datagram{from: from, data: append([]byte(nil), buf[:n]...), at: time.Now()}
		select {
		case s.in <- d:
		default:
		}
	}
}

// chip is the open port with a reader on it.
type chip struct {
	port    io.ReadWriteCloser
	packets chan []byte
	failed  chan error // gets the reader's error
}

// session opens the port, sets the chip up and passes packets until
// something fails. up is called once the chip works.
func (s *Server) session(ctx context.Context, up func()) error {
	port, err := s.Open()
	if err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	defer port.Close()
	c := &chip{port: port, packets: make(chan []byte, 64), failed: make(chan error, 1)}
	go c.read(done)

	// An earlier run may have stopped in the middle of a packet.
	if err := c.write(make([]byte, syncZeros)); err != nil {
		return err
	}
	if err := c.setup(ctx); err != nil {
		return err
	}
	up()
	s.Log.Printf("chip ready: %s", c.identity(ctx))
	s.fresh, s.unanswered = true, 0
	for len(s.in) > 0 { // sent while the chip was away: too old to be of use
		<-s.in
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-c.failed:
			return err
		case p := <-c.packets:
			s.unanswered = 0
			if s.client.IsValid() {
				// A client that has gone away is no fault of the server's.
				_, _ = s.Conn.WriteToUDPAddrPort(p, s.client)
			}
		case d := <-s.in:
			if err := s.handle(ctx, c, d); err != nil {
				return err
			}
		}
	}
}

// handle passes a client's datagram to the chip, if it is the client's turn.
func (s *Server) handle(ctx context.Context, c *chip, d datagram) error {
	if !dv3k.Whole(d.data) {
		s.drop(d, "not a chip packet")
		return nil
	}
	reset := dv3k.IsReset(d.data)
	if d.from != s.client {
		if s.client.IsValid() {
			quiet := d.at.Sub(s.last)
			restarted := reset && d.from.Addr() == s.client.Addr() && quiet >= takeoverQuiet
			if quiet < s.Idle && !restarted {
				s.drop(d, "the chip is in use by "+addr(s.client))
				return nil
			}
		}
		s.Log.Printf("client %s", addr(d.from))
		s.client = d.from
		// The chip still has the settings and the voice state of the client
		// before, unless this one starts with a reset of its own.
		if !s.fresh && !reset {
			if err := c.setup(ctx); err != nil {
				return err
			}
			s.unanswered = 0
		}
	}
	s.fresh = false
	s.last = d.at

	if s.unanswered == 0 {
		s.waiting = time.Now()
	}
	s.unanswered++
	if s.unanswered > maxUnanswered && time.Since(s.waiting) > unansweredAfter {
		return errors.New("the chip has stopped answering")
	}
	return c.write(d.data)
}

// drop counts a datagram that is not passed on, and logs now and then.
func (s *Server) drop(d datagram, why string) {
	s.dropped++
	if d.from == s.dropFrom && time.Since(s.dropLog) < dropLogEvery {
		return
	}
	if time.Since(s.dropLog) < time.Second { // many senders: not a line for each
		return
	}
	s.Log.Printf("ignored a packet from %s: %s (%d ignored so far)", addr(d.from), why, s.dropped)
	s.dropFrom, s.dropLog = d.from, time.Now()
}

// addr is a for the log: an IPv4 address without its IPv6 form.
func addr(a netip.AddrPort) string {
	return netip.AddrPortFrom(a.Addr().Unmap(), a.Port()).String()
}

func (c *chip) write(p []byte) error {
	if d, ok := c.port.(interface{ SetWriteDeadline(time.Time) error }); ok {
		_ = d.SetWriteDeadline(time.Now().Add(writeWait))
	}
	if _, err := c.port.Write(p); err != nil {
		return fmt.Errorf("write to the chip: %w", err)
	}
	return nil
}

// read cuts what the chip sends into packets until the port fails or done is
// closed.
func (c *chip) read(done <-chan struct{}) {
	var split dv3k.Splitter
	var lastRead time.Time
	buf := make([]byte, 1024)
	for {
		n, err := c.port.Read(buf)
		if err != nil {
			c.failed <- fmt.Errorf("read from the chip: %w", err)
			return
		}
		var ps [][]byte
		// Lost bytes leave a packet that never ends. Without this it would
		// take the packets after it for its own.
		for split.Partial() && time.Since(lastRead) > partialWait {
			ps = append(ps, split.Discard()...)
		}
		lastRead = time.Now()
		ps = append(ps, split.Feed(buf[:n])...)
		for _, p := range ps {
			select {
			case c.packets <- p:
			case <-done:
				return
			}
		}
	}
}

// setup resets the chip and turns its parity fields off. That is how clients
// written for an AMBEserver expect to find it.
func (c *chip) setup(ctx context.Context) error {
	if _, err := c.ask(ctx, dv3k.New(dv3k.Control, dv3k.FieldReset), dv3k.FieldReady, resetWait); err != nil {
		return fmt.Errorf("reset the chip: %w", err)
	}
	// After a reset the chip wants parity until it is told otherwise.
	if _, err := c.ask(ctx, dv3k.NewParity(dv3k.Control, dv3k.FieldParityMode, 0), dv3k.FieldParityMode, controlWait); err != nil {
		return fmt.Errorf("turn the chip's parity off: %w", err)
	}
	return nil
}

// identity is the chip's name and version, for the log.
func (c *chip) identity(ctx context.Context) string {
	var out []string
	for _, id := range []byte{dv3k.FieldProductID, dv3k.FieldVersion} {
		b, err := c.ask(ctx, dv3k.New(dv3k.Control, id), id, controlWait)
		if err != nil {
			continue
		}
		name, _, _ := strings.Cut(string(b), "\x00")
		out = append(out, fmt.Sprintf("%q", name))
	}
	if len(out) == 0 {
		return "it does not say what it is"
	}
	return strings.Join(out, " ")
}

// ask sends a control packet and waits for the control packet that starts
// with the field want. Anything else that comes meanwhile is dropped.
func (c *chip) ask(ctx context.Context, req []byte, want byte, wait time.Duration) ([]byte, error) {
	if err := c.write(req); err != nil {
		return nil, err
	}
	timeout := time.After(wait)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case err := <-c.failed:
			return nil, err
		case p := <-c.packets:
			if id, data, ok := dv3k.ControlField(p); ok && id == want {
				return data, nil
			}
		case <-timeout:
			return nil, errors.New("no answer")
		}
	}
}
