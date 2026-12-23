// Package app puts the parts together: it turns the settings into encoders,
// keeps the settings, and gathers what the control panel shows.
package app

import (
	"io"
	"log"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/w1jar/ambe-server/internal/config"
	"github.com/w1jar/ambe-server/internal/devices"
	"github.com/w1jar/ambe-server/internal/md380"
	"github.com/w1jar/ambe-server/internal/server"
	"github.com/w1jar/ambe-server/internal/softchip"
)

// Options are the settings that are not in the panel.
type Options struct {
	Version string
	// File is where the settings are kept.
	File string
	// Bind is the address the encoders listen on; the zero value is all.
	Bind netip.Addr
	// Emulator is the directory of md380-emu.
	Emulator string
	// Install is how the panel gets md380-emu installed.
	Install Installer
	// Output is where the log goes besides the panel.
	Output io.Writer
}

// App is the running program.
type App struct {
	opt     Options
	log     *Lines
	server  *server.Server
	finder  devices.Finder
	started time.Time
	host    string

	mu       sync.Mutex
	settings config.Settings
}

// Start starts the encoders in the settings file.
func Start(opt Options) *App {
	a := &App{opt: opt, log: &Lines{out: opt.Output}, started: time.Now()}
	a.host, _ = os.Hostname()
	logger := log.New(a.log, "", 0)
	a.server = &server.Server{Bind: opt.Bind, Retry: 2 * time.Second, Log: logger}
	logger.Printf("ambe-server %s", opt.Version)
	s, err := config.Load(opt.File)
	if err != nil {
		// The panel must come up all the same, to put it right.
		logger.Printf("the settings cannot be used, so the default ones are: %v", err)
		s = config.Default()
	}
	a.settings = s
	a.apply()
	return a
}

// Close stops the encoders.
func (a *App) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.server.Apply(nil, time.Second)
}

// Logf adds a line to the log.
func (a *App) Logf(format string, args ...any) { a.server.Log.Printf(format, args...) }

// Settings is the settings now.
func (a *App) Settings() config.Settings {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.settings
	s.Encoders = slices.Clone(s.Encoders)
	return s
}

// Invalid is an error in the settings a user gave.
type Invalid struct{ error }

// Change checks, saves and applies new settings.
func (a *App) Change(s config.Settings) error {
	s.Encoders = slices.Clone(s.Encoders)
	if err := s.Check(); err != nil {
		return Invalid{err}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := s.Save(a.opt.File); err != nil {
		return err
	}
	a.settings = s
	a.server.Log.Printf("new settings")
	a.apply()
	return nil
}

// apply makes the encoders those of the settings.
func (a *App) apply() {
	var chosen []string // the ports that are not for "auto"
	for _, e := range a.settings.Encoders {
		if e.Type == config.Stick && e.Device != devices.Auto {
			chosen = append(chosen, e.Device)
		}
	}
	slices.Sort(chosen)
	var specs []server.Spec
	for _, e := range a.settings.Encoders {
		spec := server.Spec{Name: e.Name, Port: e.Port, Split: e.Split}
		if e.Type == config.Software {
			spec.Software, spec.Key, spec.Open = true, config.Software, a.openSoftware
		} else {
			key := []string{config.Stick, e.Device, time.Duration(e.Baud).String()}
			if e.Device == devices.Auto {
				key = append(key, chosen...)
			}
			spec.Key = strings.Join(key, "|")
			spec.Open = func(attempt int) (io.ReadWriteCloser, error) {
				baud := e.Baud
				if baud == 0 {
					baud = devices.Speeds[attempt%len(devices.Speeds)]
				}
				return a.finder.Open(e.Device, baud, chosen)
			}
		}
		specs = append(specs, spec)
	}
	a.server.Apply(specs, time.Duration(a.settings.Idle)*time.Second)
}

func (a *App) openSoftware(int) (io.ReadWriteCloser, error) {
	v, err := md380.Dial(a.opt.Emulator)
	if err != nil {
		return nil, err
	}
	return softchip.New(v), nil
}

// Devices is the serial ports of the computer.
func (a *App) Devices() []devices.Port { return a.finder.List() }

// Status is what the panel shows.
type Status struct {
	Version  string          `json:"version"`
	Host     string          `json:"host"`
	Uptime   int64           `json:"uptime"` // seconds
	Encoders []server.Status `json:"encoders"`
	Dropped  int             `json:"dropped"`
	Vocoder  Vocoder         `json:"vocoder"`
	Log      []Line          `json:"log"`
}

// Vocoder is about the software vocoder's program.
type Vocoder struct {
	Installed bool `json:"installed"`
	// Unavailable says why it cannot be installed from the panel.
	Unavailable string `json:"unavailable"`
	Progress
}

// Status is how everything is doing.
func (a *App) Status() Status {
	encoders, dropped := a.server.Status()
	v := Vocoder{Installed: md380.Installed(a.opt.Emulator), Progress: a.opt.Install.progress()}
	switch {
	case runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64":
		v.Unavailable = "It needs a 64-bit system (amd64 or arm64)."
	case !a.opt.Install.available():
		v.Unavailable = "It can be installed from here only where ambe-server runs as the service of its Debian package."
	}
	return Status{
		Version: a.opt.Version, Host: a.host, Uptime: int64(time.Since(a.started).Seconds()),
		Encoders: encoders, Dropped: dropped, Vocoder: v, Log: a.log.Recent(),
	}
}

// InstallVocoder has md380-emu installed.
func (a *App) InstallVocoder() error {
	if why := a.Status().Vocoder.Unavailable; why != "" {
		return Invalid{errString(why)}
	}
	a.Logf("installing the software vocoder")
	return a.opt.Install.request()
}

type errString string

func (e errString) Error() string { return string(e) }
