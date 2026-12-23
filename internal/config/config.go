// Package config is the settings: what they are, what is allowed, and the
// file they are kept in.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/w1jar/ambe-server/internal/devices"
	"github.com/w1jar/ambe-server/internal/server"
)

// Types of encoder.
const (
	Stick    = "stick"
	Software = "software"
)

// Limits.
const (
	MaxEncoders = 16
	maxName     = 40
	maxIdle     = 3600
	minPort     = 1024 // the ones below are not open to the service
)

// Settings is everything the panel can change.
type Settings struct {
	// Idle is how many seconds a client must be quiet before another one gets
	// its encoder.
	Idle     int       `json:"idle"`
	Encoders []Encoder `json:"encoders"`
}

// Encoder is one stick, which can have several channels, or one software
// vocoder.
type Encoder struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Port int    `json:"port"` // UDP; encoders on the same port share the clients

	// For sticks:
	Device string `json:"device,omitempty"` // a path, or devices.Auto
	Baud   int    `json:"baud,omitempty"`   // 0 finds it out
	// Split gives each channel of a stick with several a port of its own:
	// Port and the ones after it.
	Split bool `json:"split,omitempty"`
}

// Default is an ordinary AMBEserver: one stick, on the usual port.
func Default() Settings {
	return Settings{Idle: 10, Encoders: []Encoder{{Name: "Encoder 1", Type: Stick, Port: 2460, Device: devices.Auto}}}
}

var devicePath = regexp.MustCompile(`^/dev/(serial/by-(id|path)/)?[A-Za-z0-9_][A-Za-z0-9_.:@+-]*$`)

// Check tidies s and reports what is wrong with it.
func (s *Settings) Check() error {
	if s.Idle < 1 || s.Idle > maxIdle {
		return fmt.Errorf("the idle time must be 1 to %d seconds", maxIdle)
	}
	if len(s.Encoders) == 0 {
		return errors.New("there must be at least one encoder")
	}
	if len(s.Encoders) > MaxEncoders {
		return fmt.Errorf("there can be at most %d encoders", MaxEncoders)
	}
	names, paths := map[string]bool{}, map[string]string{}
	for i := range s.Encoders {
		e := &s.Encoders[i]
		e.Name = strings.TrimSpace(e.Name)
		switch {
		case e.Name == "":
			return fmt.Errorf("encoder %d has no name", i+1)
		case utf8.RuneCountInString(e.Name) > maxName:
			return fmt.Errorf("the name of encoder %d is longer than %d characters", i+1, maxName)
		case strings.ContainsFunc(e.Name, func(r rune) bool { return !unicode.IsPrint(r) }):
			return fmt.Errorf("the name of encoder %d has characters that cannot be shown", i+1)
		case names[e.Name]:
			return fmt.Errorf("two encoders are called %q", e.Name)
		case e.Port < minPort || e.Port > 65535:
			return fmt.Errorf("%s: the UDP port must be %d to 65535", e.Name, minPort)
		}
		names[e.Name] = true
		switch e.Type {
		case Software:
			e.Device, e.Baud, e.Split = "", 0, false
		case Stick:
			if e.Baud != 0 && !slices.Contains(devices.Speeds, e.Baud) {
				return fmt.Errorf("%s: sticks do not work at %d baud", e.Name, e.Baud)
			}
			if last := e.Port + server.Channels - 1; e.Split && last > 65535 {
				return fmt.Errorf("%s: the UDP ports of its channels would go up to %d, beyond 65535", e.Name, last)
			}
			if e.Device == devices.Auto {
				break
			}
			if !devicePath.MatchString(e.Device) {
				return fmt.Errorf("%s: %q is not a serial port", e.Name, e.Device)
			}
			if other := paths[e.Device]; other != "" {
				return fmt.Errorf("%s and %s use the same serial port", other, e.Name)
			}
			paths[e.Device] = e.Name
		default:
			return fmt.Errorf("%s: unknown type %q", e.Name, e.Type)
		}
	}
	return nil
}

// Load reads the settings from path. Without the file they are the default.
func Load(path string) (Settings, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	} else if err != nil {
		return Settings{}, err
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		return Settings{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := s.Check(); err != nil {
		return Settings{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// Save writes the settings to path. A power cut leaves the old file or the
// new one.
func (s Settings) Save(path string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	err = errors.Join(err, f.Chmod(0o644), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
