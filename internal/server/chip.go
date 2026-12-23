package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/w1jar/ambe-server/internal/dv3k"
)

const (
	// partialWait is how long the rest of a packet from the chip may take.
	partialWait = 250 * time.Millisecond

	resetWait   = 1500 * time.Millisecond
	controlWait = 500 * time.Millisecond
	writeWait   = time.Second

	// syncZeros is longer than any packet: it ends one that the chip is
	// still waiting to see the end of. The chip skips zeros between packets.
	syncZeros = dv3k.MaxFields + 8
)

// chip is the open port with a reader on it.
type chip struct {
	port    io.ReadWriteCloser
	packets chan []byte
	failed  chan error // gets the reader's error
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

// identity is the chip's name and version, for people.
func (c *chip) identity(ctx context.Context) string {
	var out []string
	for _, id := range []byte{dv3k.FieldProductID, dv3k.FieldVersion} {
		b, err := c.ask(ctx, dv3k.New(dv3k.Control, id), id, controlWait)
		if err != nil {
			continue
		}
		name, _, _ := strings.Cut(string(b), "\x00")
		name = strings.Map(func(r rune) rune {
			if r > '~' || r < ' ' {
				return '?'
			}
			return r
		}, name)
		out = append(out, strings.TrimSpace(name))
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
