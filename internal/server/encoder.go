package server

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/w1jar/ambe-server/internal/dv3k"
)

const (
	// A chip that has left this many packets unanswered for this long has
	// stopped working.
	maxUnanswered   = 50
	unansweredAfter = 2 * time.Second
)

// encoder is one chip. Its own goroutine talks to it.
type encoder struct {
	task
	server *Server
	port   *port
	in     chan datagram

	// The server's lock is for these.
	spec    Spec
	ready   bool
	problem string
	device  string
	chip    string
	client  netip.AddrPort // who has it; the zero value is nobody
	since   time.Time      // when the client got it
	last    time.Time      // when the client's last packet came
	asked   string         // the rate the client asked for
	rate    string         // and the one the chip has answered to
	refused bool           // with a no
	encoded uint64
	decoded uint64
}

// run keeps the encoder working until ctx ends.
func (e *encoder) run(ctx context.Context) {
	s := e.server
	lastErr := ""
	for attempt := 0; ; attempt++ {
		err := e.session(ctx, attempt, func() { lastErr, attempt = "", -1 })
		if ctx.Err() != nil {
			return
		}
		msg := err.Error()
		s.mu.Lock()
		e.ready, e.problem = false, msg
		// The same failure on every attempt is logged once.
		if msg != lastErr {
			s.Log.Printf("%s: %s; trying again every %s", e.spec.Name, msg, s.Retry)
			lastErr = msg
		}
		s.mu.Unlock()
		pause(ctx, s.Retry)
	}
}

// session opens the chip, sets it up and passes packets until something
// fails. up is called once the chip works.
func (e *encoder) session(ctx context.Context, attempt int, up func()) error {
	s := e.server
	stream, err := e.spec.Open(attempt)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	defer stream.Close()
	c := &chip{port: stream, packets: make(chan []byte, 64), failed: make(chan error, 1)}
	go c.read(done)

	// An earlier run may have stopped in the middle of a packet.
	if err := c.write(make([]byte, syncZeros)); err != nil {
		return err
	}
	if err := c.setup(ctx); err != nil {
		return err
	}
	identity := c.identity(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	up()

	s.mu.Lock()
	for len(e.in) > 0 { // sent while the chip was away: too old to be of use
		<-e.in
	}
	e.ready, e.problem, e.chip, e.rate, e.device = true, "", identity, "", ""
	if n, ok := stream.(interface{ Name() string }); ok {
		e.device = n.Name()
	}
	s.Log.Printf("%s: ready: %s", e.spec.Name, identity)
	s.mu.Unlock()

	var (
		client     netip.AddrPort // whose packets went to the chip last
		fresh      = true         // nobody has used it since it was set up
		unanswered int            // packets to the chip since its last answer
		waiting    time.Time      // when the first of them was sent
	)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-c.failed:
			return err
		case p := <-c.packets:
			unanswered = 0
			if client.IsValid() {
				e.answer(client, p)
			}
		case d := <-e.in:
			// The chip still has the settings and the voice state of the
			// client before, unless this one starts with a reset of its own.
			if d.change && !fresh && !d.reset {
				client = netip.AddrPort{}
				if err := c.setup(ctx); err != nil {
					return err
				}
				unanswered = 0
			}
			fresh, client = false, d.from
			if unanswered == 0 {
				waiting = time.Now()
			}
			unanswered++
			// A program does not answer at rates it cannot work at, and says
			// itself when it has failed.
			if !e.spec.Software && unanswered > maxUnanswered && time.Since(waiting) > unansweredAfter {
				return errors.New("the chip has stopped answering")
			}
			if err := c.write(d.data); err != nil {
				return err
			}
		}
	}
}

// answer passes a packet of the chip on to the client.
func (e *encoder) answer(client netip.AddrPort, p []byte) {
	s := e.server
	s.mu.Lock()
	switch p[3] {
	case dv3k.Channel:
		e.encoded++
	case dv3k.Speech:
		e.decoded++
	case dv3k.Control:
		if ok, is := dv3k.RateAnswer(p); is && client == e.client {
			e.rate, e.refused = e.asked, !ok
			if !ok {
				s.Log.Printf("%s: cannot work at the rate %s asked for: %s", e.spec.Name, addr(client), e.asked)
			}
		}
	}
	conn := e.port.conn
	s.mu.Unlock()
	if conn != nil {
		// A client that has gone away is no fault of the server's.
		_, _ = conn.WriteToUDPAddrPort(p, client)
	}
}
