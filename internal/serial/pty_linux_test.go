package serial

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// pty returns the master of a new pseudo-terminal and the path of its slave.
func pty(t *testing.T) (*os.File, string) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	raw, err := m.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var ioErr error
	if err := raw.Control(func(fd uintptr) {
		if ioErr = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); ioErr == nil {
			n, ioErr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
		}
	}); err != nil || ioErr != nil {
		t.Fatal(err, ioErr)
	}
	return m, fmt.Sprintf("/dev/pts/%d", n)
}

func TestOpenRaw(t *testing.T) {
	m, path := pty(t)
	p, err := Open(path, 460800, false)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	// Every byte value must pass both ways as it is: no echo, no line
	// editing, no translation.
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	for _, c := range []struct {
		name     string
		from, to *os.File
	}{{"in", m, p}, {"out", p, m}} {
		if _, err := c.from.Write(all); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(all))
		_ = c.to.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.ReadFull(c.to, got); err != nil || !bytes.Equal(got, all) {
			t.Fatalf("%s: %v, % x", c.name, err, got)
		}
	}

	raw, _ := p.SyscallConn()
	_ = raw.Control(func(fd uintptr) {
		tio, err := unix.IoctlGetTermios(int(fd), unix.TCGETS2)
		if err != nil || tio.Ospeed != 460800 || tio.Ispeed != 460800 || tio.Cflag&unix.CRTSCTS != 0 {
			t.Errorf("speed: %v, %+v", err, tio)
		}
	})
}

func TestCloseEndsRead(t *testing.T) {
	_, path := pty(t)
	p, err := Open(path, 230400, false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := p.Read(make([]byte, 1)); done <- err }()
	time.Sleep(20 * time.Millisecond)
	p.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Error("read ended without an error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read goes on after Close")
	}
}

func TestOpenRefuses(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, file + "-missing"} {
		if p, err := Open(path, 460800, false); err == nil {
			p.Close()
			t.Errorf("%s opened", path)
		}
	}
	if _, err := Open(file, 0, false); err == nil {
		t.Error("speed 0 taken")
	}
}

func TestFlowControl(t *testing.T) {
	_, path := pty(t)
	p, err := Open(path, 921600, true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	raw, _ := p.SyscallConn()
	_ = raw.Control(func(fd uintptr) {
		tio, err := unix.IoctlGetTermios(int(fd), unix.TCGETS2)
		if err != nil || tio.Ospeed != 921600 || tio.Cflag&unix.CRTSCTS == 0 {
			t.Errorf("%v, %+v", err, tio)
		}
	})
}
