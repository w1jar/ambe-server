// Package devices finds serial ports, and the AMBE sticks among them.
package devices

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"

	"github.com/w1jar/ambe-server/internal/serial"
)

// Auto stands for the first stick that no other encoder uses.
const Auto = "auto"

// Speeds are the ones that sticks have, the usual one first. The last is that
// of sticks with three channels.
var Speeds = []int{460800, 230400, withFlow}

// withFlow is the speed at which sticks use flow control.
const withFlow = 921600

var (
	errNoStick = errors.New("no AMBE stick found that is free; plug one in, or choose its port in the settings")
	errInUse   = errors.New("another encoder uses this port")
)

// stick is what udev calls the USB chips that AMBE sticks have. Other serial
// ports are not tried: what the server sends could upset what is there, such
// as the modem of a hotspot.
var stick = regexp.MustCompile(`(?i)^usb-(FTDI_FT23[01]X_|.*(ThumbDV|DVstick|DV3000|AMBE))`)

// Port is a serial port.
type Port struct {
	Path  string `json:"path"`
	Name  string `json:"name"`  // for people
	Stick bool   `json:"stick"` // it looks like an AMBE stick
}

// Finder finds ports and keeps track of those in use.
type Finder struct {
	Dir string // "/dev"; the zero value too

	mu   sync.Mutex
	used map[string]bool
}

func (f *Finder) dir() string {
	if f.Dir == "" {
		return "/dev"
	}
	return f.Dir
}

// List is the serial ports of the computer. A USB port comes with the name
// that stays the same wherever it is plugged in.
func (f *Finder) List() []Port {
	out := []Port{}
	named := map[string]bool{}
	byID, _ := filepath.Glob(filepath.Join(f.dir(), "serial/by-id/*"))
	for _, path := range byID {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		named[real] = true
		name := filepath.Base(path)
		out = append(out, Port{path, name + " (" + filepath.Base(real) + ")", stick.MatchString(name)})
	}
	for _, pattern := range []string{"ttyUSB*", "ttyACM*", "ttyAMA*"} {
		paths, _ := filepath.Glob(filepath.Join(f.dir(), pattern))
		for _, path := range paths {
			if !named[path] {
				out = append(out, Port{path, filepath.Base(path), false})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Port) int {
		switch {
		case a.Stick == b.Stick:
			return 0
		case a.Stick:
			return -1
		}
		return 1
	})
	return out
}

// Open opens the port at path, or with Auto a stick that is neither in use
// nor in reserved.
func (f *Finder) Open(path string, baud int, reserved []string) (io.ReadWriteCloser, error) {
	real, err := f.claim(path, reserved)
	if err != nil {
		return nil, err
	}
	file, err := serial.Open(real, baud, baud == withFlow)
	if err != nil {
		f.release(real)
		return nil, err
	}
	return &open{File: file, release: sync.OnceFunc(func() { f.release(real) })}, nil
}

func (f *Finder) claim(path string, reserved []string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	real := ""
	if path == Auto {
		var not []string
		for _, r := range reserved {
			if r, err := filepath.EvalSymlinks(r); err == nil {
				not = append(not, r)
			}
		}
		for _, p := range f.List() {
			r, err := filepath.EvalSymlinks(p.Path)
			if p.Stick && err == nil && !f.used[r] && !slices.Contains(not, r) {
				real = r
				break
			}
		}
		if real == "" {
			return "", errNoStick
		}
	} else {
		var err error
		if real, err = filepath.EvalSymlinks(path); err != nil {
			return "", err
		}
		if f.used[real] {
			return "", errInUse
		}
	}
	if f.used == nil {
		f.used = map[string]bool{}
	}
	f.used[real] = true
	return real, nil
}

func (f *Finder) release(real string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.used, real)
}

type open struct {
	*os.File
	release func()
}

func (o *open) Close() error {
	defer o.release()
	return o.File.Close()
}
