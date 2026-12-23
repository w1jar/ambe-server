// Package server puts AMBE-3000 chips on the network: each UDP datagram from
// a client goes to a chip, and each packet of the chip goes to the client in
// a datagram of its own.
//
// A chip (here: an encoder, though it decodes too) keeps state from frame to
// frame, so one client uses it at a time. A chip with several channels is an
// encoder for each of them. Encoders on the same UDP port are a
// pool: a new client gets one that is free. With one encoder on a port, that
// is an ordinary AMBEserver.
package server

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/w1jar/ambe-server/internal/dv3k"
)

const (
	// takeoverQuiet is how long the client must have been quiet before a
	// reset from another port of its address takes its encoder over: that is
	// the same program after a restart, or after it opened its link again.
	takeoverQuiet = 200 * time.Millisecond

	dropLogEvery = 10 * time.Second
)

// Spec says what an encoder is.
type Spec struct {
	Name string
	Port int // UDP
	// Split gives each channel of a chip with several its own port: Port and
	// the ones after it.
	Split bool
	// Software is set for an encoder that is a program and not a chip.
	Software bool
	// Open opens the byte stream to the chip. It is called again whenever the
	// stream or the chip has failed; attempt counts the calls since the chip
	// last worked. If the stream has a Name method, the status shows it.
	Open func(attempt int) (io.ReadWriteCloser, error)
	// Key stands for what Open opens. When the settings change, an encoder
	// whose Key and Port are the same keeps running, and keeps its client.
	Key string
}

func (s Spec) ports() []int {
	out := []int{s.Port}
	for n := 1; s.Split && n < Channels; n++ {
		out = append(out, s.Port+n)
	}
	return out
}

// Server runs encoders. Set the fields before the first Apply.
type Server struct {
	// Bind is the address to listen on; the zero value is all of them.
	Bind netip.Addr
	// Retry is the gap between attempts to get an encoder or a port to work.
	Retry time.Duration
	Log   *log.Logger

	applying sync.Mutex // held for the whole of Apply

	mu    sync.Mutex // for all below, and the encoders' and ports' fields
	idle  time.Duration
	units []*unit // in the order of preference
	ports map[int]*port

	dropped  int
	dropFrom netip.AddrPort
	dropLog  time.Time
}

// task is a goroutine that can be stopped.
type task struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func start(f func(context.Context)) task {
	ctx, cancel := context.WithCancel(context.Background())
	t := task{cancel, make(chan struct{})}
	go func() { defer close(t.done); f(ctx) }()
	return t
}

func (t task) stop() { t.cancel(); <-t.done }

// port is a UDP port that has encoders.
type port struct {
	task
	number int
	conn   *net.UDPConn // nil while it cannot be opened
	err    string       // then: why
}

type datagram struct {
	from   netip.AddrPort
	data   []byte
	at     time.Time
	reset  bool // it starts with a reset
	change bool // it is the first of a new client

	channel int // of the chip
}

// Apply makes specs the encoders, in this order of preference. idle is how
// long a client must be quiet before another one gets its encoder. Encoders
// that are the same as before are not disturbed.
func (s *Server) Apply(specs []Spec, idle time.Duration) {
	s.applying.Lock()
	defer s.applying.Unlock()

	s.mu.Lock()
	s.idle = idle
	old := slices.Clone(s.units)
	keep := make([]*unit, len(specs))
	// Those with the same name come first: of two software encoders on one
	// port, the right one is to go.
	for _, sameName := range []bool{true, false} {
		for i, spec := range specs {
			if keep[i] != nil {
				continue
			}
			at := slices.IndexFunc(old, func(u *unit) bool {
				return u.spec.Key == spec.Key && u.spec.Port == spec.Port && u.spec.Split == spec.Split && (!sameName || u.spec.Name == spec.Name)
			})
			if at >= 0 {
				keep[i] = old[at]
				keep[i].spec.Name = spec.Name
				old = slices.Delete(old, at, at+1)
			}
		}
	}
	s.units = slices.DeleteFunc(slices.Clone(keep), func(u *unit) bool { return u == nil })
	var closing []*port
	for n, p := range s.ports {
		if !slices.ContainsFunc(specs, func(spec Spec) bool { return slices.Contains(spec.ports(), n) }) {
			closing = append(closing, p)
			delete(s.ports, n)
		}
	}
	s.mu.Unlock()

	// A new encoder may need the device of one that goes, so wait for it.
	for _, u := range old {
		u.cancel()
	}
	for _, u := range old {
		u.stop()
	}
	for _, p := range closing {
		p.stop()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ports == nil {
		s.ports = map[int]*port{}
	}
	for i, spec := range specs {
		var ports []*port
		for _, n := range spec.ports() {
			p := s.ports[n]
			if p == nil {
				p = &port{number: n}
				s.ports[n] = p
				p.task = start(func(ctx context.Context) { s.serve(ctx, p) })
			}
			ports = append(ports, p)
		}
		if keep[i] == nil {
			u := &unit{server: s, ports: ports, spec: spec, in: make(chan datagram, 64*Channels)}
			u.resize(1)
			keep[i] = u
			u.task = start(u.run)
		}
	}
	s.units = keep
}

// serve opens the port and hands out what comes in, until ctx ends.
func (s *Server) serve(ctx context.Context, p *port) {
	for ctx.Err() == nil {
		conn, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(s.Bind, uint16(p.number))))
		if err == nil {
			s.portState(p, conn, "")
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			err = s.receive(p, conn)
			stop()
			conn.Close()
		}
		if ctx.Err() != nil {
			return
		}
		s.portState(p, nil, fmt.Sprintf("UDP port %d: %v", p.number, err))
		pause(ctx, s.Retry)
	}
}

func (s *Server) portState(p *port, conn *net.UDPConn, problem string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if problem != "" && problem != p.err {
		s.Log.Printf("%s; trying again every %s", problem, s.Retry)
	}
	p.conn, p.err = conn, problem
}

func (s *Server) receive(p *port, conn *net.UDPConn) error {
	buf := make([]byte, 4096)
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			return err
		}
		d := datagram{from: from, data: slices.Clone(buf[:n]), at: time.Now()}
		d.reset = dv3k.IsReset(d.data)
		s.route(p, d)
	}
}

// route gives a client's datagram to its encoder. A new client gets one if
// it can.
func (s *Server) route(p *port, d datagram) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !dv3k.Whole(d.data) {
		s.drop(d, "not a chip packet")
		return
	}
	var own *encoder
	for _, u := range s.units {
		for _, e := range u.encoders {
			if e.port() == p && e.client == d.from {
				own = e
			}
		}
	}
	e := own
	if e == nil || !e.unit.ready {
		// A client whose encoder has failed waits for it, for the settings it
		// made there. With a reset it starts anew, and may do so elsewhere.
		if own != nil && !d.reset {
			s.drop(d, "its encoder does not work")
			return
		}
		var why string
		if e, why = s.free(p, d); e == nil {
			s.drop(d, why)
			return
		}
		if own != nil {
			own.client = netip.AddrPort{}
		}
		s.Log.Printf("%s: client %s", e.name(), addr(d.from))
		d.change = true
		e.client, e.since, e.rate = d.from, d.at, ""
	}
	e.last = d.at
	if d.reset {
		e.rate = ""
	}
	if r := dv3k.RateAsked(d.data); r != "" {
		e.asked = r
	}
	d.channel = e.channel
	select {
	case e.unit.in <- d:
	default: // the chip is stuck, and will be found so
	}
}

// free is an encoder of the port for a new client: one that nobody has, or
// else the one whose client has been quiet for the longest time, if that is
// long enough. If there is none, why says so.
func (s *Server) free(p *port, d datagram) (best *encoder, why string) {
	working, sameHost := 0, (*encoder)(nil)
	for _, u := range s.units {
		for _, e := range u.encoders {
			if e.port() != p || !u.ready {
				continue
			}
			working++
			if !e.client.IsValid() {
				return e, ""
			}
			quiet := d.at.Sub(e.last)
			if quiet >= s.idle && (best == nil || e.last.Before(best.last)) {
				best = e
			}
			if d.reset && d.from.Addr() == e.client.Addr() && quiet >= takeoverQuiet && (sameHost == nil || e.last.Before(sameHost.last)) {
				sameHost = e
			}
		}
	}
	if best == nil {
		best = sameHost
	}
	switch {
	case best != nil:
		return best, ""
	case working == 0:
		return nil, "no encoder is ready"
	case working == 1:
		return nil, "the encoder is in use"
	default:
		return nil, "all encoders are in use"
	}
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

// addr is a for people: an IPv4 address without its IPv6 form.
func addr(a netip.AddrPort) string {
	return netip.AddrPortFrom(a.Addr().Unmap(), a.Port()).String()
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// Status is how an encoder is doing.
type Status struct {
	Name     string `json:"name"`
	Channel  int    `json:"channel"`  // from 1, of the chip's
	Channels int    `json:"channels"` // how many the chip has
	Port     int    `json:"port"`
	Software bool   `json:"software"`
	Ready    bool   `json:"ready"`
	Problem  string `json:"problem"` // why it is not ready, once known
	Device   string `json:"device"`
	Chip     string `json:"chip"` // what it calls itself
	Client   string `json:"client"`
	Since    int64  `json:"since"` // ms since the client got it
	Quiet    int64  `json:"quiet"` // ms since the client's last packet
	InUse    bool   `json:"inUse"` // another client would not get it now
	Rate     string `json:"rate"`
	Refused  bool   `json:"refused"` // it cannot work at that rate
	Encoded  uint64 `json:"encoded"` // frames since it was started
	Decoded  uint64 `json:"decoded"`
}

// Status is how the encoders are doing, and how many packets were ignored.
func (s *Server) Status() (encoders []Status, dropped int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	encoders = []Status{}
	now := time.Now()
	for _, u := range s.units {
		for _, e := range u.encoders {
			p := e.port()
			st := Status{
				Name: u.spec.Name, Channel: e.channel + 1, Channels: len(u.encoders),
				Port: p.number, Software: u.spec.Software,
				Ready: u.ready && p.conn != nil, Problem: u.problem, Device: u.device, Chip: u.chip,
				Rate: e.rate, Refused: e.refused, Encoded: e.encoded, Decoded: e.decoded,
			}
			if p.err != "" {
				st.Problem = p.err
			}
			if e.client.IsValid() {
				quiet := now.Sub(e.last)
				st.Client, st.InUse = addr(e.client), quiet < s.idle
				st.Since, st.Quiet = now.Sub(e.since).Milliseconds(), quiet.Milliseconds()
			}
			encoders = append(encoders, st)
		}
	}
	return encoders, s.dropped
}
