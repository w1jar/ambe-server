package app

import (
	"os"
	"path/filepath"
	"strings"
)

// Installer asks for the installation of md380-emu, which takes root, and
// this program has no rights. It leaves a file; ambe-server-install.path sees
// it and starts a service that runs a fixed script. The script takes nothing
// from the file: that it is there is all it says.
type Installer struct {
	Script  string // what the service runs
	Request string // the file to leave
	State   string // the directory where the script says how it goes
}

// DefaultInstaller is the one in the Debian package.
var DefaultInstaller = Installer{
	Script:  "/usr/lib/ambe-server/install-vocoder",
	Request: "/run/ambe-server/install-vocoder",
	State:   "/run/ambe-server-install",
}

// Progress is how an installation goes.
type Progress struct {
	State  string `json:"state"` // "", "running", "done" or "failed"
	Output string `json:"output"`
}

func (i Installer) available() bool {
	if _, err := os.Stat(i.Script); err != nil {
		return false
	}
	_, err := os.Stat(filepath.Dir(i.Request))
	return err == nil
}

func (i Installer) request() error { return os.WriteFile(i.Request, nil, 0o644) }

func (i Installer) progress() Progress {
	if _, err := os.Stat(i.Request); err == nil {
		return Progress{State: "running"}
	}
	state, err := os.ReadFile(filepath.Join(i.State, "state"))
	if err != nil {
		return Progress{}
	}
	out, _ := os.ReadFile(filepath.Join(i.State, "log"))
	if len(out) > 8000 {
		out = out[len(out)-8000:]
	}
	return Progress{strings.TrimSpace(string(state)), strings.ToValidUTF8(string(out), "")}
}
