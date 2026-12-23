package md380

import (
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/w1jar/ambe-server/internal/softchip"
)

// connect starts a relay for the emulator in dir.
func connect(t *testing.T, dir string) (*Vocoder, chan error, error) {
	a, b := net.Pipe()
	ended := make(chan error, 1)
	go func() { ended <- Relay(dir, b, b); b.Close() }()
	v, err := open(a)
	if err == nil {
		t.Cleanup(func() { v.Close() })
	}
	return v, ended, err
}

func TestNotInstalled(t *testing.T) {
	if _, _, err := connect(t, t.TempDir()); err == nil || !strings.Contains(err.Error(), ErrNotInstalled.Error()) {
		t.Errorf("%v", err)
	}
	if _, err := Dial(t.TempDir()); err != ErrNotInstalled {
		t.Errorf("%v", err)
	}
}

func TestDoesNotRun(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"qemu-arm-static": "#!/bin/sh\necho no such luck\nexit 1\n", "md380-emu": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := connect(t, dir); err == nil || !strings.Contains(err.Error(), "no such luck") {
		t.Errorf("%v", err)
	}
}

// real is the directory of md380-emu, for tests that need it: MD380_DIR, or
// where it is installed.
func real(t *testing.T) string {
	dir := os.Getenv("MD380_DIR")
	if dir == "" {
		dir = Dir
	}
	if !Installed(dir) {
		t.Skip("md380-emu is not here")
	}
	return dir
}

func TestRealEmulator(t *testing.T) {
	v, ended, err := connect(t, real(t))
	if err != nil {
		t.Fatal(err)
	}
	// A 700 Hz tone goes through it and is still one.
	var strength, other float64
	for n := range 50 {
		var pcm softchip.PCM
		for i := range pcm {
			pcm[i] = int16(8000 * math.Sin(2*math.Pi*700*float64(n*len(pcm)+i)/8000))
		}
		f, err := v.Encode(&pcm)
		if err != nil {
			t.Fatal(err)
		}
		out, err := v.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		if n >= 10 {
			strength += power(out, 700)
			other += power(out, 1700)
		}
	}
	if strength < 100*other || strength/40 < 500*500 {
		t.Errorf("700 Hz: %.0f, 1700 Hz: %.0f", strength/40, other/40)
	}
	v.Close()
	select {
	case err := <-ended:
		if err != nil && !strings.Contains(err.Error(), "closed") {
			t.Errorf("the relay ended with %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("the relay did not end")
	}
}

// TestEnds checks that the end of an idle vocoder is noticed.
func TestEnds(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	go func() { _ = send(b, kindReady, nil); _ = send(b, kindFailed, []byte("no more")) }()
	v, err := open(a)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	select {
	case <-v.Over():
		if v.Err() == nil || !strings.Contains(v.Err().Error(), "no more") {
			t.Errorf("%v", v.Err())
		}
	case <-time.After(3 * time.Second):
		t.Error("not noticed")
	}
	if _, err := v.Encode(&softchip.PCM{}); err == nil {
		t.Error("it still codes")
	}
}

// TestEmulatorEnds is TestEnds with a real emulator that is killed.
func TestEmulatorEnds(t *testing.T) {
	v, _, err := connect(t, real(t))
	if err != nil {
		t.Fatal(err)
	}
	tasks, _ := filepath.Glob("/proc/self/task/*/children")
	for _, path := range tasks {
		b, _ := os.ReadFile(path)
		for _, id := range strings.Fields(string(b)) {
			pid, _ := strconv.Atoi(id)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	select {
	case <-v.Over():
		if !strings.Contains(v.Err().Error(), "md380-emu has ended") {
			t.Errorf("%v", v.Err())
		}
	case <-time.After(3 * time.Second):
		t.Error("not noticed")
	}
}

// power is how strong a tone is in pcm.
func power(pcm *softchip.PCM, hz float64) float64 {
	var re, im float64
	for i, v := range pcm {
		s, c := math.Sincos(2 * math.Pi * hz * float64(i) / 8000)
		re, im = re+float64(v)*c, im+float64(v)*s
	}
	n := float64(len(pcm)) / 2
	return (re*re + im*im) / (n * n)
}
