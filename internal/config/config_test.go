package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDefault(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || !reflect.DeepEqual(s, Default()) {
		t.Fatalf("%+v %v", s, err)
	}
	if err := s.Check(); err != nil {
		t.Error(err)
	}
	if len(s.Encoders) != 1 || s.Encoders[0].Type != Stick || s.Encoders[0].Port != 2460 {
		t.Errorf("not an ordinary AMBEserver: %+v", s)
	}
}

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := Settings{Idle: 3, Encoders: []Encoder{
		{Name: "A", Type: Stick, Port: 2460, Device: "/dev/serial/by-id/usb-FTDI_FT230X_Basic_UART_DA0123-if00-port0", Baud: 230400, Split: true},
		{Name: "B", Type: Software, Port: 2461},
	}}
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || !reflect.DeepEqual(got, s) {
		t.Errorf("%+v %v", got, err)
	}
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("a broken file was taken")
	}
}

func TestCheck(t *testing.T) {
	for want, change := range map[string]func(*Settings){
		"idle":           func(s *Settings) { s.Idle = 0 },
		"at least one":   func(s *Settings) { s.Encoders = nil },
		"at most":        func(s *Settings) { s.Encoders = make([]Encoder, MaxEncoders+1) },
		"no name":        func(s *Settings) { s.Encoders[0].Name = "  " },
		"longer":         func(s *Settings) { s.Encoders[0].Name = strings.Repeat("x", 41) },
		"cannot be show": func(s *Settings) { s.Encoders[0].Name = "a\nb" },
		"are called":     func(s *Settings) { s.Encoders[1].Name = s.Encoders[0].Name },
		"UDP port":       func(s *Settings) { s.Encoders[0].Port = 80 },
		"beyond 65535":   func(s *Settings) { s.Encoders[0].Port, s.Encoders[0].Split = 65534, true },
		"baud":           func(s *Settings) { s.Encoders[0].Baud = 9600 },
		"unknown type":   func(s *Settings) { s.Encoders[0].Type = "" },
		"same serial":    func(s *Settings) { s.Encoders[1].Device = s.Encoders[0].Device },
		`"/etc/passwd"`:  func(s *Settings) { s.Encoders[0].Device = "/etc/passwd" },
		`"/dev/../etc`:   func(s *Settings) { s.Encoders[0].Device = "/dev/../etc/passwd" },
		`"/dev/serial/`:  func(s *Settings) { s.Encoders[0].Device = "/dev/serial/by-id/../../sda" },
		`"" is not`:      func(s *Settings) { s.Encoders[0].Device = "" },
	} {
		s := Settings{Idle: 5, Encoders: []Encoder{
			{Name: "A", Type: Stick, Port: 2460, Device: "/dev/ttyUSB0"},
			{Name: "B", Type: Stick, Port: 2460, Device: "/dev/ttyUSB1"},
		}}
		if err := s.Check(); err != nil {
			t.Fatal(err)
		}
		change(&s)
		if err := s.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}
