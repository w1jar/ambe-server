// Package md380 codes voice with md380-emu, the vocoder of a DMR radio's
// firmware in an ARM emulator, as DVSwitch packages it.
//
// md380-emu is a program with a UDP port, open to the whole network, and one
// encoder and one decoder. Relay starts one and speaks to it for the server
// at the other end of a stream; Dial is that other end. In the Debian package
// the relay is a service of its own, started for each stream, that has no
// network but its own loopback.
//
// On the stream, a message is a kind (one byte), a length (two bytes, big
// endian) and that much data. The relay starts with ready or failed; after
// that each voice frame is answered by one the other way.
package md380

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/w1jar/ambe-server/internal/ambe2"
	"github.com/w1jar/ambe-server/internal/softchip"
)

// Dir is where the package of md380-emu puts it.
const Dir = "/opt/md380-emu"

// Socket is where the Debian package's relay service listens.
const Socket = "/run/ambe-server-vocoder.sock"

const (
	kindReady  = 'r'
	kindFailed = 'x' // with the reason
	kindPCM    = 'p' // samples, little endian
	kindVoice  = 'v' // an ambe2.Frame
)

const (
	pcmLen   = 2 * softchip.Samples
	voiceLen = len(ambe2.Frame{})

	startWait = 20 * time.Second // the emulator on a small computer
	frameWait = 3 * time.Second
)

// ErrNotInstalled is returned while md380-emu is not there.
var ErrNotInstalled = errors.New("the software vocoder is not installed")

// Installed reports whether md380-emu is in dir.
func Installed(dir string) bool {
	for _, name := range command(dir, 0)[:2] {
		if st, err := os.Stat(name); err != nil || !st.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func command(dir string, port int) []string {
	return []string{filepath.Join(dir, "qemu-arm-static"), filepath.Join(dir, "md380-emu"), "-S", fmt.Sprint(port)}
}

func send(w io.Writer, kind byte, data []byte) error {
	m := make([]byte, 3, 3+len(data))
	m[0] = kind
	binary.BigEndian.PutUint16(m[1:], uint16(len(data)))
	_, err := w.Write(append(m, data...))
	return err
}

func receive(r io.Reader) (kind byte, data []byte, err error) {
	var head [3]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, nil, err
	}
	data = make([]byte, binary.BigEndian.Uint16(head[1:]))
	_, err = io.ReadFull(r, data)
	return head[0], data, err
}

// Vocoder is a running md380-emu. It implements softchip.Vocoder.
type Vocoder struct {
	stream  io.ReadWriteCloser
	answers chan answer
	over    chan struct{} // closed at the end, when err is set
	err     error
}

type answer struct {
	kind byte
	data []byte
}

// Dial gets a vocoder from the relay service, or from a relay it starts
// itself where the service does not exist.
func Dial(dir string) (*Vocoder, error) {
	if !Installed(dir) {
		return nil, ErrNotInstalled
	}
	if _, err := os.Stat(Socket); err == nil {
		conn, err := net.DialTimeout("unix", Socket, frameWait)
		if err != nil {
			return nil, fmt.Errorf("software vocoder: %w", err)
		}
		return open(conn)
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self, "vocoder", "-dir", dir)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return open(&process{out, in, cmd})
}

// process is the stream to a relay that is a child.
type process struct {
	io.Reader
	in  io.WriteCloser
	cmd *exec.Cmd
}

func (p *process) Write(b []byte) (int, error) { return p.in.Write(b) }

func (p *process) Close() error {
	p.in.Close() // the relay ends its emulator, then itself
	kill := time.AfterFunc(frameWait, func() { _ = p.cmd.Process.Kill() })
	defer kill.Stop()
	_ = p.cmd.Wait()
	return nil
}

// open waits for the relay at the other end of stream to be ready.
func open(stream io.ReadWriteCloser) (*Vocoder, error) {
	v := &Vocoder{stream: stream, answers: make(chan answer, 1), over: make(chan struct{})}
	go v.listen()
	if _, err := v.wait(startWait, kindReady, 0); err != nil {
		stream.Close()
		return nil, err
	}
	return v, nil
}

// listen reads what the relay sends, so that its end is noticed at once and
// not only when there is voice to code.
func (v *Vocoder) listen() {
	defer close(v.over)
	for {
		kind, data, err := receive(v.stream)
		switch {
		case errors.Is(err, io.EOF):
			err = errors.New("it has ended")
		case err == nil && kind == kindFailed:
			err = errors.New(string(data))
		case err == nil:
			select {
			case v.answers <- answer{kind, data}:
				continue
			default:
				err = errUnexpected
			}
		}
		v.err = fmt.Errorf("software vocoder: %w", err)
		return
	}
}

var errUnexpected = errors.New("unexpected answer")

// wait waits for an answer of the given kind and size.
func (v *Vocoder) wait(limit time.Duration, kind byte, size int) ([]byte, error) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case a := <-v.answers:
		if a.kind != kind || len(a.data) != size {
			return nil, fmt.Errorf("software vocoder: %w", errUnexpected)
		}
		return a.data, nil
	case <-v.over:
		return nil, v.err
	case <-timer.C:
		return nil, errors.New("software vocoder: no answer")
	}
}

func (v *Vocoder) ask(kind byte, data []byte, want byte, size int) ([]byte, error) {
	select {
	case <-v.over:
		return nil, v.err
	default:
	}
	// A relay that does not read must not hold up the server.
	stuck := time.AfterFunc(frameWait, func() { v.stream.Close() })
	err := send(v.stream, kind, data)
	stuck.Stop()
	if err != nil {
		// What the relay said last tells more.
		select {
		case <-v.over:
			return nil, v.err
		case <-time.After(100 * time.Millisecond):
			return nil, fmt.Errorf("software vocoder: %w", err)
		}
	}
	return v.wait(frameWait, want, size)
}

// Over is closed when the vocoder has ended; Err then says why.
func (v *Vocoder) Over() <-chan struct{} { return v.over }

// Err is why the vocoder has ended. Only for use after Over.
func (v *Vocoder) Err() error { return v.err }

// Encode codes a frame of samples.
func (v *Vocoder) Encode(pcm *softchip.PCM) (f ambe2.Frame, err error) {
	b := make([]byte, 0, pcmLen)
	for _, s := range pcm {
		b = binary.LittleEndian.AppendUint16(b, uint16(s))
	}
	b, err = v.ask(kindPCM, b, kindVoice, voiceLen)
	copy(f[:], b)
	return f, err
}

// Decode turns a coded frame into samples.
func (v *Vocoder) Decode(f ambe2.Frame) (*softchip.PCM, error) {
	b, err := v.ask(kindVoice, f[:], kindPCM, pcmLen)
	if err != nil {
		return nil, err
	}
	var pcm softchip.PCM
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return &pcm, nil
}

// Close ends the vocoder.
func (v *Vocoder) Close() error { return v.stream.Close() }
