package server

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/w1jar/ambe-server/internal/dv3k"
)

const (
	// A chip that has left this many packets unanswered for this long has
	// stopped working.
	maxUnanswered   = 50
	unansweredAfter = 2 * time.Second
)

var errStopped = errors.New("the chip has stopped answering")

// unit is one chip. Its own goroutine talks to it.
type unit struct {
	task
	server *Server
	in     chan datagram

	// The server's lock is for these.
	spec     Spec
	ports    []*port
	ready    bool
	problem  string
	device   string
	chip     string
	encoders []*encoder // one, or one for each channel of the chip
}

// encoder is a chip, or a channel of a chip that has several.
type encoder struct {
	unit    *unit
	channel int // from 0

	// The server's lock is for these.
	client  netip.AddrPort // who has it; the zero value is nobody
	since   time.Time      // when the client got it
	last    time.Time      // when the client's last packet came
	asked   string         // the rate the client asked for
	rate    string         // and the one the chip has answered to
	refused bool           // with a no
	encoded uint64
	decoded uint64
}

func (e *encoder) port() *port { return e.unit.ports[e.channel%len(e.unit.ports)] }

func (e *encoder) name() string {
	if len(e.unit.encoders) == 1 {
		return e.unit.spec.Name
	}
	return fmt.Sprintf("%s, channel %d", e.unit.spec.Name, e.channel+1)
}

// resize makes the unit have n encoders. Those that stay keep their clients.
func (u *unit) resize(n int) {
	for len(u.encoders) < n {
		u.encoders = append(u.encoders, &encoder{unit: u, channel: len(u.encoders)})
	}
	u.encoders = u.encoders[:n:n]
}

// run keeps the chip working until ctx ends.
func (u *unit) run(ctx context.Context) {
	s := u.server
	lastErr := ""
	for attempt := 0; ; attempt++ {
		err := u.session(ctx, attempt, func() { lastErr, attempt = "", -1 })
		if ctx.Err() != nil {
			return
		}
		msg := err.Error()
		s.mu.Lock()
		u.ready, u.problem = false, msg
		// The same failure on every attempt is logged once.
		if msg != lastErr {
			s.Log.Printf("%s: %s; trying again every %s", u.spec.Name, msg, s.Retry)
			lastErr = msg
		}
		s.mu.Unlock()
		pause(ctx, s.Retry)
	}
}

// session opens the chip, sets it up and passes packets until something
// fails. up is called once the chip works.
func (u *unit) session(ctx context.Context, attempt int, up func()) error {
	s := u.server
	stream, err := u.spec.Open(attempt)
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
	info := map[byte][]byte{}
	c.about(ctx, info, dv3k.FieldProductID, dv3k.FieldVersion)
	channels := 1
	if strings.Contains(string(info[dv3k.FieldProductID]), "3003") {
		channels = Channels
		c.about(ctx, info, dv3k.FieldGetCfg, dv3k.FieldReadCfg)
		if err := c.channels(ctx); err != nil {
			// It still works like a chip that has one.
			s.Log.Printf("%s: only one channel of the chip is used: %v", u.spec.Name, err)
			channels = 1
			if err := c.setup(ctx); err != nil {
				return err
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	up()

	s.mu.Lock()
	for len(u.in) > 0 { // sent while the chip was away: too old to be of use
		<-u.in
	}
	u.resize(channels)
	for _, e := range u.encoders {
		e.rate = ""
	}
	u.ready, u.problem, u.chip, u.device = true, "", identity(info), ""
	if n, ok := stream.(interface{ Name() string }); ok {
		u.device = n.Name()
	}
	s.Log.Printf("%s: ready: %s", u.spec.Name, u.chip)
	s.mu.Unlock()

	if channels > 1 {
		return u.several(ctx, c, info)
	}
	return u.one(ctx, c)
}

// one passes packets between a chip with one channel and its clients.
func (u *unit) one(ctx context.Context, c *chip) error {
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
				u.answer(0, client, p)
			}
		case d := <-u.in:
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
			if !u.spec.Software && unanswered > maxUnanswered && time.Since(waiting) > unansweredAfter {
				return errStopped
			}
			if err := c.write(d.data); err != nil {
				return err
			}
		}
	}
}

// several passes packets between a chip with several channels and their
// clients.
func (u *unit) several(ctx context.Context, c *chip, info map[byte][]byte) error {
	m := &mux{info: info}
	for {
		// First of all, what came in goes to the queue of its channel: in the
		// common one, a client that sends a lot would crowd out the others.
		for more := true; more; {
			select {
			case d := <-u.in:
				m.take(d.channel, d)
			default:
				more = false
			}
		}
		packet, replies := m.step(time.Now())
		for _, r := range replies {
			u.answer(r.lane, r.to, r.packet)
		}
		if m.dead(time.Now()) {
			return errStopped
		}
		if packet != nil {
			if err := c.write(packet); err != nil {
				return err
			}
			// Taking answers comes before sending more.
			select {
			case p := <-c.packets:
				if err := u.pass(m, p); err != nil {
					return err
				}
			default:
			}
			continue
		}
		var lost <-chan time.Time
		if len(m.sent) > 0 {
			lost = time.After(voiceLost / 4)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-c.failed:
			return err
		case p := <-c.packets:
			if err := u.pass(m, p); err != nil {
				return err
			}
		case d := <-u.in:
			m.take(d.channel, d)
		case <-lost:
		}
	}
}

func (u *unit) pass(m *mux, p []byte) error {
	replies, err := m.answer(p)
	for _, r := range replies {
		u.answer(r.lane, r.to, r.packet)
	}
	return err
}

// answer passes a packet of a channel on to the client.
func (u *unit) answer(channel int, client netip.AddrPort, p []byte) {
	s := u.server
	s.mu.Lock()
	e := u.encoders[channel]
	switch p[3] {
	case dv3k.Channel:
		e.encoded++
	case dv3k.Speech:
		e.decoded++
	case dv3k.Control:
		if ok, is := dv3k.RateAnswer(p); is && client == e.client {
			e.rate, e.refused = e.asked, !ok
			if !ok {
				s.Log.Printf("%s: cannot work at the rate %s asked for: %s", e.name(), addr(client), e.asked)
			}
		}
	}
	conn := e.port().conn
	s.mu.Unlock()
	if conn != nil {
		// A client that has gone away is no fault of the server's.
		_, _ = conn.WriteToUDPAddrPort(p, client)
	}
}
