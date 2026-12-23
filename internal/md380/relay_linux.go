package md380

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/w1jar/ambe-server/internal/ambe2"
)

// Relay runs an md380-emu for the stream until the stream ends.
func Relay(dir string, r io.Reader, w io.Writer) error {
	err := relay(dir, r, w)
	if err != nil {
		_ = send(w, kindFailed, []byte(err.Error()))
	}
	return err
}

func relay(dir string, r io.Reader, w io.Writer) error {
	if !Installed(dir) {
		return ErrNotInstalled
	}
	// The emulator is to end with the thread that starts it (Pdeathsig), so
	// that thread must stay.
	runtime.LockOSThread()
	conn, e, err := launch(dir)
	if err != nil {
		return err
	}
	defer e.stop()
	if err := send(w, kindReady, nil); err != nil {
		return err
	}
	served := make(chan error, 1)
	go func() { served <- serve(conn, r, w) }()
	select {
	case err := <-served:
		return err
	case <-e.ended:
		return e.err()
	}
}

// serve answers the requests on r until it ends.
func serve(conn *net.UDPConn, r io.Reader, w io.Writer) error {
	for {
		kind, data, err := receive(r)
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		answer, size := byte(kindVoice), voiceLen
		switch {
		case kind == kindPCM && len(data) == pcmLen:
		case kind == kindVoice && len(data) == voiceLen:
			answer, size = kindPCM, pcmLen
		default:
			return errors.New("unexpected request")
		}
		if _, err := conn.Write(data); err != nil {
			return fmt.Errorf("md380-emu: %w", err)
		}
		data, err = frame(conn, size, frameWait)
		if err != nil {
			return fmt.Errorf("md380-emu: %w", err)
		}
		if err := send(w, answer, data); err != nil {
			return err
		}
	}
}

// emulator is a running md380-emu.
type emulator struct {
	cmd   *exec.Cmd
	said  tail
	ended chan struct{}
}

func (e *emulator) stop() { _ = e.cmd.Process.Kill(); <-e.ended }

// err is for an emulator that has ended.
func (e *emulator) err() error { return fmt.Errorf("md380-emu has ended: %s", e.said.String()) }

// launch starts an emulator on a free port and waits until it answers.
func launch(dir string) (*net.UDPConn, *emulator, error) {
	loopback := net.IPv4(127, 0, 0, 1)
	free, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, nil, err
	}
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()

	args := command(dir, port)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	e := &emulator{cmd: cmd, ended: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = &e.said, &e.said
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("start md380-emu: %w", err)
	}
	go func() {
		if err := cmd.Wait(); err != nil {
			_, _ = fmt.Fprintf(&e.said, " %v", err)
		}
		close(e.ended)
	}()

	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: loopback, Port: port})
	if err != nil {
		e.stop()
		return nil, nil, err
	}
	for deadline := time.Now().Add(startWait - time.Second); time.Now().Before(deadline); {
		select {
		case <-e.ended:
			return nil, nil, e.err()
		default:
		}
		_, _ = conn.Write(ambe2.Silence[:])
		if _, err := frame(conn, pcmLen, 250*time.Millisecond); err != nil {
			time.Sleep(50 * time.Millisecond) // not listening yet
			continue
		}
		// Answers to earlier tries must not pass for later ones.
		for {
			if _, err := frame(conn, pcmLen, 300*time.Millisecond); err != nil {
				return conn, e, nil
			}
		}
	}
	e.stop()
	return nil, nil, errors.New("md380-emu does not answer")
}

// frame waits for a datagram of the given size.
func frame(conn *net.UDPConn, size int, wait time.Duration) ([]byte, error) {
	buf := make([]byte, 2048)
	if err := conn.SetReadDeadline(time.Now().Add(wait)); err != nil {
		return nil, err
	}
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return nil, err
		}
		if n == size {
			return buf[:n], nil
		}
	}
}

// tail keeps the end of what a program prints. It is read after the program
// has ended.
type tail struct{ b []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 300 {
		t.b = append([]byte(nil), t.b[len(t.b)-300:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return strings.Join(strings.Fields(string(t.b)), " ") }
