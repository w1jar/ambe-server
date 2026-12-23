package panel

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/w1jar/ambe-server/internal/app"
	"github.com/w1jar/ambe-server/internal/config"
)

type rig struct {
	t    *testing.T
	h    http.Handler
	dir  string
	file string
	inst app.Installer
}

func freePort(t *testing.T) int {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func settings(port int) config.Settings {
	return config.Settings{Idle: 5, Encoders: []config.Encoder{{Name: "One", Type: config.Software, Port: port}}}
}

func start(t *testing.T) *rig {
	dir := t.TempDir()
	r := &rig{t: t, dir: dir, file: filepath.Join(dir, "settings.json"), inst: app.Installer{
		Script: filepath.Join(dir, "script"), Request: filepath.Join(dir, "request"), State: dir,
	}}
	// Not the default: that would look for sticks on this computer.
	if err := settings(freePort(t)).Save(r.file); err != nil {
		t.Fatal(err)
	}
	a := app.Start(app.Options{Version: "1.2.3", File: r.file, Bind: netip.MustParseAddr("127.0.0.1"), Emulator: dir, Install: r.inst})
	t.Cleanup(a.Close)
	r.h = Handler(a, []string{"ambe.example.org"})
	return r
}

func (r *rig) do(method, path, body string, header ...string) *http.Response {
	r.t.Helper()
	q := httptest.NewRequest(method, "http://192.0.2.7:2460"+path, strings.NewReader(body))
	if body != "" {
		q.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i < len(header); i += 2 {
		if header[i] == "Host" {
			q.Host = header[i+1]
		} else {
			q.Header.Set(header[i], header[i+1])
		}
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, q)
	return w.Result()
}

func (r *rig) want(code int, resp *http.Response) string {
	r.t.Helper()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != code {
		r.t.Fatalf("status %d, want %d: %s", resp.StatusCode, code, b)
	}
	return string(b)
}

func TestStatusAndPage(t *testing.T) {
	r := start(t)
	if b := r.want(200, r.do("GET", "/", "")); !strings.Contains(b, "<title>ambe-server") {
		t.Error("no page")
	}
	var s app.Status
	if err := json.Unmarshal([]byte(r.want(200, r.do("GET", "/api/status", ""))), &s); err != nil {
		t.Fatal(err)
	}
	if s.Version != "1.2.3" || len(s.Encoders) != 1 || s.Encoders[0].Name != "One" || s.Vocoder.Installed || len(s.Log) == 0 {
		t.Errorf("%+v", s)
	}
	r.want(404, r.do("GET", "/other", ""))
}

func TestSettings(t *testing.T) {
	r := start(t)
	s := settings(freePort(t))
	s.Encoders[0].Name = " Two "
	b, _ := json.Marshal(s)
	if got := r.want(200, r.do("PUT", "/api/settings", string(b))); !strings.Contains(got, `"Two"`) {
		t.Errorf("%s", got)
	}
	if onDisk, err := config.Load(r.file); err != nil || onDisk.Encoders[0].Name != "Two" {
		t.Errorf("%+v %v", onDisk, err)
	}
	for _, bad := range []string{`{}`, `{"idle":5,"encoders":[],"x":1}`, `nonsense`, strings.Replace(string(b), "software", "tape", 1)} {
		r.want(400, r.do("PUT", "/api/settings", bad))
	}
	r.want(415, r.do("PUT", "/api/settings", string(b), "Content-Type", "text/plain"))
	if got := r.want(200, r.do("GET", "/api/settings", "")); !strings.Contains(got, `"Two"`) || !strings.Contains(got, `"devices":[`) {
		t.Errorf("%s", got)
	}
	// A disk that cannot be written to is not the user's fault, and the
	// settings stay as they are.
	if err := os.RemoveAll(r.dir); err != nil {
		t.Fatal(err)
	}
	s.Encoders[0].Name = "Three"
	b, _ = json.Marshal(s)
	r.want(500, r.do("PUT", "/api/settings", string(b)))
	if got := r.want(200, r.do("GET", "/api/settings", "")); !strings.Contains(got, `"Two"`) {
		t.Errorf("%s", got)
	}
}

func TestKeepsOtherSitesOut(t *testing.T) {
	r := start(t)
	b, _ := json.Marshal(settings(freePort(t)))
	put := func(header ...string) *http.Response { return r.do("PUT", "/api/settings", string(b), header...) }
	r.want(403, put("Origin", "http://evil.example.com"))
	r.want(403, put("Sec-Fetch-Site", "cross-site"))
	r.want(403, r.do("POST", "/api/vocoder/install", "", "Origin", "http://evil.example.com"))
	r.want(200, put("Origin", "http://192.0.2.7:2460"))
	for host, code := range map[string]int{
		"evil.example.com:2460": 421, "": 421, "notlocal": 200, "pi.local:2460": 200, "[2001:db8::1]:2460": 200,
		"localhost:2460": 200, "pi.fritz.box": 200, "AMBE.example.org:2460": 200, "local.example.com": 421,
	} {
		if got := r.do("GET", "/api/status", "", "Host", host); got.StatusCode != code {
			t.Errorf("host %q: %d, want %d", host, got.StatusCode, code)
		}
	}
}

func TestInstall(t *testing.T) {
	r := start(t)
	r.want(400, r.do("POST", "/api/vocoder/install", "")) // no script: not the package
	if err := os.WriteFile(r.inst.Script, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		t.Helper()
		var s app.Status
		if err := json.Unmarshal([]byte(r.want(200, r.do("GET", "/api/status", ""))), &s); err != nil {
			t.Fatal(err)
		}
		return s.Vocoder.State + "|" + s.Vocoder.Output
	}
	if resp := r.do("POST", "/api/vocoder/install", ""); resp.StatusCode == 400 {
		t.Skip("not on this architecture")
	}
	if got := state(); got != "running|" {
		t.Errorf("asked: %q", got)
	}
	// What the script does.
	for name, text := range map[string]string{"log": "Reading package lists", "state": "failed\n"} {
		if err := os.WriteFile(filepath.Join(r.dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.Remove(r.inst.Request)
	if got := state(); got != "failed|Reading package lists" {
		t.Errorf("then: %q", got)
	}
}
