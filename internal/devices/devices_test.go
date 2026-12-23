package devices

import (
	"os"
	"path/filepath"
	"testing"
)

const stickName = "usb-FTDI_FT230X_Basic_UART_DA0123AB-if00-port0"

func finder(t *testing.T) *Finder {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "serial/by-id"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ttyUSB0", "ttyUSB1", "ttyACM0"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, to := range map[string]string{
		stickName: "ttyUSB1",
		"usb-Silicon_Labs_CP2102_USB_to_UART_Bridge_Controller_0001-if00-port0": "ttyUSB0",
	} {
		if err := os.Symlink("../../"+to, filepath.Join(dir, "serial/by-id", name)); err != nil {
			t.Fatal(err)
		}
	}
	dir, _ = filepath.EvalSymlinks(dir)
	return &Finder{Dir: dir}
}

func TestList(t *testing.T) {
	f := finder(t)
	got := f.List()
	if len(got) != 3 || !got[0].Stick || got[1].Stick || got[2].Stick {
		t.Fatalf("%+v", got)
	}
	if got[0].Path != filepath.Join(f.Dir, "serial/by-id", stickName) || got[0].Name != stickName+" (ttyUSB1)" || got[2].Name != "ttyACM0" {
		t.Errorf("%+v", got)
	}
}

func TestStickNames(t *testing.T) {
	for name, want := range map[string]bool{
		"usb-FTDI_DVstick-33_DV330001-if00-port0":   true,
		"usb-FTDI_ThumbDV_DV0001-if00-port0":        true,
		"usb-FTDI_FT232R_USB_UART_A0001-if00-port0": false,
	} {
		if stick.MatchString(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
}

func TestClaim(t *testing.T) {
	f := finder(t)
	usb1 := filepath.Join(f.Dir, "ttyUSB1")
	real, err := f.claim(Auto, nil)
	if err != nil || real != usb1 {
		t.Fatalf("%q %v", real, err)
	}
	// There is no second stick; other ports are not tried.
	if real, err := f.claim(Auto, nil); err != errNoStick {
		t.Errorf("%q %v", real, err)
	}
	if _, err := f.claim(usb1, nil); err != errInUse {
		t.Errorf("%v", err)
	}
	f.release(real)
	// One that the settings give to another encoder is left for that one.
	if _, err := f.claim(Auto, []string{usb1}); err != errNoStick {
		t.Errorf("%v", err)
	}
	if _, err := f.claim(filepath.Join(f.Dir, "ttyUSB7"), nil); err == nil {
		t.Error("claimed a port that is not there")
	}
	// Opening fails here, for it is a plain file: it must be free again.
	if _, err := f.Open(Auto, 460800, nil); err == nil || len(f.used) != 0 {
		t.Errorf("%v, in use: %v", err, f.used)
	}
}
