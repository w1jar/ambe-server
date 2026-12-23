// Command ambe-server puts AMBE-3000 vocoder chips on serial ports, and
// software that stands in for them, on the network, over UDP. It has a
// control panel for a web browser.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/w1jar/ambe-server/internal/app"
	"github.com/w1jar/ambe-server/internal/md380"
	"github.com/w1jar/ambe-server/internal/panel"
)

var version = "dev"

func main() {
	log.SetFlags(0) // the journal adds the time
	run := serve
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "vocoder" {
		run, args = vocoder, args[1:]
	}
	if err := run(args); err != nil {
		log.Fatal("ambe-server: ", err)
	}
}

// vocoder is the relay to one md380-emu. The server starts it, or systemd
// does for the server; see package md380.
func vocoder(args []string) error {
	flags := flag.NewFlagSet("vocoder", flag.ExitOnError)
	dir := flags.String("dir", md380.Dir, "directory of md380-emu")
	_ = flags.Parse(args)
	return md380.Relay(*dir, os.Stdin, os.Stdout)
}

func serve(args []string) error {
	flags := flag.NewFlagSet("ambe-server", flag.ExitOnError)
	file := flags.String("settings", "ambe-server.json", "file for the settings made in the control panel")
	address := flags.String("panel", ":2460", "TCP address of the control panel; empty for none")
	hosts := flags.String("panel-hosts", "", "names, separated by commas, that the control panel may be opened by besides local ones")
	bind := flags.String("bind", "", "IP address the encoders listen on; empty for all")
	emulator := flags.String("md380", md380.Dir, "directory of md380-emu, the software vocoder")
	showVersion := flags.Bool("version", false, "print the version and exit")
	_ = flags.Parse(args)
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	opt := app.Options{Version: version, File: *file, Emulator: *emulator, Install: app.DefaultInstaller, Output: os.Stderr}
	if *bind != "" {
		var err error
		if opt.Bind, err = netip.ParseAddr(*bind); err != nil {
			return fmt.Errorf("-bind: %w", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a := app.Start(opt)
	defer a.Close()
	if *address == "" {
		<-ctx.Done()
		return nil
	}
	web := panel.Server(panel.Handler(a, strings.FieldsFunc(*hosts, func(r rune) bool { return r == ',' || r == ' ' })))
	defer context.AfterFunc(ctx, func() { web.Close() })()
	// The encoders work without the panel, so it may come up later.
	for last := ""; ctx.Err() == nil; {
		l, err := net.Listen("tcp", *address)
		if err == nil {
			a.Logf("control panel on TCP %s", l.Addr())
			if err = web.Serve(l); errors.Is(err, http.ErrServerClosed) {
				break
			}
		}
		if err.Error() != last {
			last = err.Error()
			a.Logf("control panel: %s; trying again every 5s", last)
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
	return nil
}
