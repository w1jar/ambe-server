// Package serial opens a serial port as a raw byte stream.
package serial

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// asyncLowLatency is ASYNC_LOW_LATENCY of the kernel's tty_flags.h.
const asyncLowLatency = 1 << 13

// Open opens the port at path at baud bits per second: 8 data bits, no
// parity, one stop bit. With flow, the device can hold the data back (RTS and
// CTS); a device without those lines must not have it. The port is taken for this process
// alone, and what was waiting in its buffers is dropped. Read, Write, the
// deadlines and Close may be used from different goroutines.
func Open(path string, baud int, flow bool) (*os.File, error) {
	if baud <= 0 {
		return nil, fmt.Errorf("open %s: bad speed %d", path, baud)
	}
	// O_NONBLOCK keeps the open from waiting for a carrier and lets the Go
	// runtime wait for data, so Close ends a Read and deadlines work.
	f, err := os.OpenFile(path, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	raw, err := f.SyscallConn()
	if err == nil {
		var setErr error
		err = raw.Control(func(fd uintptr) { setErr = configure(int(fd), uint32(baud), flow) })
		if err == nil {
			err = setErr
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("set up %s: %w", path, err)
	}
	return f, nil
}

func configure(fd int, baud uint32, flow bool) error {
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS2)
	if err != nil {
		return err // not a serial port
	}
	if err := unix.IoctlSetInt(fd, unix.TIOCEXCL, 0); err != nil {
		return err
	}
	// BOTHER: the speed is the number in Ispeed and Ospeed, so any speed the
	// hardware can make will do.
	*t = unix.Termios{
		Cflag:  unix.CS8 | unix.CREAD | unix.CLOCAL | unix.BOTHER,
		Ispeed: baud,
		Ospeed: baud,
	}
	if flow {
		t.Cflag |= unix.CRTSCTS
	}
	t.Cc[unix.VMIN] = 1
	if err := unix.IoctlSetTermios(fd, unix.TCSETS2, t); err != nil {
		return err
	}
	lowLatency(fd)
	return unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIOFLUSH)
}

// lowLatency asks the driver to pass bytes on at once. An FTDI chip, as in
// the ThumbDV, otherwise holds the end of each answer for up to 16 ms, most
// of a 20 ms voice frame. A driver that cannot do it is left as it is.
func lowLatency(fd int) {
	// struct serial_struct: five 32-bit fields, the fifth is flags. The
	// buffer is larger than the struct on any architecture.
	var ss [32]int32
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCGSERIAL, uintptr(unsafe.Pointer(&ss))); e != 0 {
		return
	}
	ss[4] |= asyncLowLatency
	_, _, _ = unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCSSERIAL, uintptr(unsafe.Pointer(&ss)))
}
