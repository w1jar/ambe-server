// Command ambe-server puts an AMBE-3000 vocoder chip on a serial port on the
// network, over UDP.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/w1jar/ambe-server/internal/serial"
	"github.com/w1jar/ambe-server/internal/server"
)

var version = "dev"

func main() {
	log.SetFlags(0) // the journal adds the time
	if err := run(); err != nil {
		log.Fatal("ambe-server: ", err)
	}
}

func run() error {
	device := flag.String("device", "/dev/ttyUSB0", "serial port of the chip")
	baud := flag.Int("baud", 460800, "speed of the serial port (older sticks: 230400)")
	listen := flag.String("listen", ":2460", "UDP address to listen on")
	idle := flag.Duration("idle", 10*time.Second, "how long a client must be quiet before another one gets the chip")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	switch {
	case flag.NArg() > 0:
		return fmt.Errorf("unexpected argument %q", flag.Arg(0))
	case *device == "":
		return fmt.Errorf("-device is empty")
	case *baud <= 0:
		return fmt.Errorf("-baud must be above 0")
	case *listen == "":
		return fmt.Errorf("-listen is empty")
	case *idle <= 0:
		return fmt.Errorf("-idle must be above 0")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	addr, err := net.ResolveUDPAddr("udp", *listen)
	if err != nil {
		return err
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return err
	}
	log.Printf("ambe-server %s: %s at %d baud, listening on UDP %s", version, *device, *baud, conn.LocalAddr())
	s := &server.Server{
		Conn:  conn,
		Open:  func() (io.ReadWriteCloser, error) { return open(*device, *baud) },
		Idle:  *idle,
		Retry: 2 * time.Second,
		Log:   log.Default(),
	}
	return s.Run(ctx)
}

func open(device string, baud int) (io.ReadWriteCloser, error) {
	f, err := serial.Open(device, baud)
	if err != nil {
		return nil, err // not f: a nil *os.File in the interface is not nil
	}
	return f, nil
}
