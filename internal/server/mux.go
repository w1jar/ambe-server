package server

import (
	"errors"
	"net/netip"
	"time"

	"github.com/w1jar/ambe-server/internal/dv3k"
)

// Channels is how many channels a chip that has several has: the AMBE-3003.
const Channels = 3

const (
	// The chip has room for two packets of a type, and loses what comes
	// beyond that.
	maxSent = 2

	// A packet that has no answer after this long is taken for lost. Answers
	// come much faster, in the order of the packets.
	voiceLost   = 200 * time.Millisecond
	controlLost = time.Second

	// maxQueue is how many packets of one client wait for their turn: more
	// than a second of voice in both directions.
	maxQueue = 128

	// A chip with this many lost packets and no answer in between, for the
	// time of unansweredAfter, has stopped working.
	maxLost = 10
)

var errSelfReset = errors.New("the chip has reset itself")

// mux makes the channels of one chip look like a chip each. A client's
// packets get the number of its channel, and the answers lose it. What would
// change the whole chip, such as a reset, is done for the one channel, or
// answered here. It only turns packets into packets: session sends them.
type mux struct {
	// info is the chip's answers to questions about itself.
	info  map[byte][]byte
	lanes [Channels]lane
	sent  []sent // to the chip and not answered yet, in that order
	turn  int    // the lane that may send first

	lost      int // packets since the last answer
	lostSince time.Time
}

// lane is one channel.
type lane struct {
	client netip.AddrPort
	used   bool // a client has had it since it was set up
	parity bool // the client gets parity fields
	queue  []item
}

// item is a packet that waits for its turn, or an answer that does not need
// the chip but must not come before the ones the client asked for earlier.
type item struct {
	typ  byte
	body []byte // without the channel
	then then
}

// then is what is done when the chip has answered, or at once for an answer
// that does not need it.
type then struct {
	answer  []byte // for the client in place of the chip's own answer
	local   bool   // there is no packet for the chip
	quiet   bool   // nothing for the client
	channel bool   // the client named channel 0, and gets that back
	parity  *bool  // turns the client's parity fields on or off
}

type sent struct {
	lane int
	typ  byte // of the answer
	at   time.Time
	to   netip.AddrPort
	then then
}

// reply is a packet for a client.
type reply struct {
	lane   int
	to     netip.AddrPort
	packet []byte
}

var on, off = true, false

// restore is the settings of a channel after a reset, as far as clients can
// change them, then a fresh start for its voice. The rate is that of DMR: the
// one the chip would have by itself depends on how the stick was built.
var restore = []byte{
	dv3k.FieldRateT, dv3k.RateTFEC,
	dv3k.FieldChannelFmt, 0, 0,
	dv3k.FieldSpeechFmt, 0, 0,
	dv3k.FieldGain, 0, 0,
	dv3k.FieldInit, 3, // coder and decoder; also sets the flags for both
}

// forChannel is a packet for a channel of the chip.
func forChannel(channel int, typ byte, body []byte) []byte {
	return dv3k.New(typ, append([]byte{dv3k.FieldChannel0 + byte(channel)}, body...)...)
}

// take takes a client's datagram for a channel.
func (m *mux) take(channel int, d datagram) {
	l := &m.lanes[channel]
	if d.change {
		l.queue = nil
		if l.used && !d.reset {
			l.add(item{dv3k.Control, restore, then{quiet: true, parity: &off}})
		}
	}
	l.client, l.used = d.from, true
	for _, p := range dv3k.Split(d.data) {
		fields, ok := dv3k.Parse(p)
		if !ok {
			continue // damaged: the chip would not answer it either
		}
		named := len(fields) > 0 && fields[0].ID == dv3k.FieldChannel0
		if named {
			fields = fields[1:]
		}
		if p[3] == dv3k.Control {
			m.control(l, fields, named)
		} else if len(fields) > 0 {
			l.add(item{typ: p[3], body: join(fields)})
		}
	}
}

func join(fields []dv3k.Field) (body []byte) {
	for _, f := range fields {
		body = append(append(body, f.ID), f.Data...)
	}
	return body
}

func (l *lane) add(i item) {
	if len(l.queue) < maxQueue {
		l.queue = append(l.queue, i)
	}
}

// control sorts the fields of a control packet: some are for the channel,
// the others are about the whole chip.
func (m *mux) control(l *lane, fields []dv3k.Field, named bool) {
	var pass []dv3k.Field
	var local []byte
	var parity *bool
	for _, f := range fields {
		switch f.ID {
		case dv3k.FieldReset, dv3k.FieldSoftReset:
			l.queue = nil
			l.add(item{dv3k.Control, restore, then{answer: []byte{dv3k.FieldReady}, parity: &on}})
			return
		case dv3k.FieldRateT, dv3k.FieldRateP, dv3k.FieldECMode, dv3k.FieldDCMode, dv3k.FieldCompand,
			dv3k.FieldChannelFmt, dv3k.FieldSpeechFmt, dv3k.FieldGain, dv3k.FieldInit:
			pass = append(pass, f)
		case dv3k.FieldParityMode:
			parity = &off
			if f.Data[0] != 0 {
				parity = &on
			}
			local = append(local, f.ID, dv3k.Accepted)
		case dv3k.FieldProductID, dv3k.FieldVersion, dv3k.FieldGetCfg, dv3k.FieldReadCfg:
			if said, ok := m.info[f.ID]; ok {
				local = append(append(local, f.ID), said...)
			}
		default:
			local = append(local, f.ID, dv3k.Refused)
		}
	}
	if pass != nil {
		l.add(item{dv3k.Control, join(pass), then{channel: named}})
	}
	if local != nil {
		l.add(item{dv3k.Control, nil, then{answer: local, local: true, channel: named, parity: parity}})
	}
}

// step gives the next packet for the chip, nil if there is none now, and the
// answers that are due before it.
func (m *mux) step(now time.Time) (packet []byte, replies []reply) {
	m.expire(now)
	for n := range m.lanes {
		channel := (m.turn + n) % len(m.lanes)
		l := &m.lanes[channel]
		for len(l.queue) > 0 {
			next := l.queue[0]
			if !next.then.local {
				if m.waiting(func(s sent) bool { return s.typ == answerType(next.typ) }) >= maxSent {
					break
				}
				l.queue = l.queue[1:]
				m.sent = append(m.sent, sent{channel, answerType(next.typ), now, l.client, next.then})
				m.turn = channel + 1
				return forChannel(channel, next.typ, next.body), replies
			}
			if m.waiting(func(s sent) bool { return s.lane == channel }) > 0 {
				break
			}
			l.queue = l.queue[1:]
			replies = append(replies, m.reply(sent{lane: channel, typ: dv3k.Control, to: l.client, then: next.then}, nil)...)
		}
	}
	return nil, replies
}

func (m *mux) waiting(which func(sent) bool) (n int) {
	for _, s := range m.sent {
		if which(s) {
			n++
		}
	}
	return n
}

// expire gives up on answers that do not come.
func (m *mux) expire(now time.Time) {
	keep := m.sent[:0]
	for _, s := range m.sent {
		limit := voiceLost
		if s.typ == dv3k.Control {
			limit = controlLost
		}
		if now.Sub(s.at) < limit {
			keep = append(keep, s)
			continue
		}
		if m.lost == 0 {
			m.lostSince = s.at
		}
		m.lost++
	}
	m.sent = keep
}

// dead reports whether the chip has stopped answering.
func (m *mux) dead(now time.Time) bool {
	return m.lost >= maxLost && now.Sub(m.lostSince) > unansweredAfter
}

// answerType is the type of the answer to a packet.
func answerType(typ byte) byte {
	switch typ {
	case dv3k.Speech:
		return dv3k.Channel
	case dv3k.Channel:
		return dv3k.Speech
	}
	return typ
}

// answer takes a packet of the chip and gives what the client gets for it.
func (m *mux) answer(p []byte) ([]reply, error) {
	typ, body, channel := p[3], p[4:], -1
	if id := int(body[0]) - dv3k.FieldChannel0; id >= 0 && id < Channels {
		channel, body = id, body[1:]
		// In control packets it is a field with an answer: 0, for accepted.
		if typ == dv3k.Control && len(body) > 0 && body[0] == dv3k.Accepted {
			body = body[1:]
		}
	}
	if typ == dv3k.Control && len(body) > 0 && body[0] == dv3k.FieldReady {
		return nil, errSelfReset // the settings of all channels are gone
	}
	m.lost = 0
	for i, s := range m.sent {
		if s.typ == typ && (channel < 0 || s.lane == channel) {
			m.sent = append(m.sent[:i], m.sent[i+1:]...)
			return m.reply(s, body), nil
		}
	}
	return nil, nil // too late
}

// reply makes the packet for the client.
func (m *mux) reply(s sent, body []byte) []reply {
	if s.then.parity != nil {
		m.lanes[s.lane].parity = *s.then.parity
	}
	if s.then.answer != nil {
		body = s.then.answer
	}
	if s.then.quiet || len(body) == 0 {
		return nil
	}
	if s.then.channel {
		body = append([]byte{dv3k.FieldChannel0, dv3k.Accepted}, body...)
	}
	packet := dv3k.New
	if m.lanes[s.lane].parity {
		packet = dv3k.NewParity
	}
	return []reply{{s.lane, s.to, packet(s.typ, body...)}}
}
