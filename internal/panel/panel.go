// Package panel is the control panel: a web page and the JSON it works with.
//
// There is no login. Everybody who can reach the panel can use it; what it
// keeps out is web pages from elsewhere that a user has open.
package panel

import (
	_ "embed"
	"encoding/json"
	"errors"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/w1jar/ambe-server/internal/app"
	"github.com/w1jar/ambe-server/internal/config"
	"github.com/w1jar/ambe-server/internal/devices"
)

//go:embed index.html
var page []byte

const maxBody = 64 << 10

// Handler serves the panel. hosts are the names it may be called by besides
// those of a local network.
func Handler(a *app.App, hosts []string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		_, _ = w.Write(page)
	})
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		reply(w, a.Status())
	})
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		reply(w, struct {
			Settings config.Settings `json:"settings"`
			Devices  []devices.Port  `json:"devices"`
		}{a.Settings(), a.Devices()})
	})
	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
			http.Error(w, "send JSON", http.StatusUnsupportedMediaType)
			return
		}
		var s config.Settings
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			http.Error(w, "the settings cannot be read: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := a.Change(s); err != nil {
			fail(w, err)
			return
		}
		reply(w, a.Settings())
	})
	mux.HandleFunc("POST /api/vocoder/install", func(w http.ResponseWriter, r *http.Request) {
		if err := a.InstallVocoder(); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	h := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A page elsewhere can have its own name point here, and would then
		// be allowed to use the panel.
		if !local(r.Host, hosts) {
			http.Error(w, "The control panel does not know this name. Use the computer's address, or add the name to PANEL_HOSTS in /etc/default/ambe-server.", http.StatusMisdirectedRequest)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		h.ServeHTTP(w, r)
	})
}

// Server is an HTTP server for h.
func Server(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
}

// localNames are the domains that nobody can have on the internet.
var localNames = []string{".fritz.box", ".local", ".lan", ".home", ".home.arpa", ".internal", ".localdomain", ".localhost"}

func local(host string, more []string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return true
	}
	if host == "" {
		return false
	}
	return !strings.Contains(host, ".") ||
		slices.ContainsFunc(localNames, func(n string) bool { return strings.HasSuffix(host, n) }) ||
		slices.ContainsFunc(more, func(n string) bool { return strings.EqualFold(host, n) })
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	if errors.As(err, new(app.Invalid)) {
		code = http.StatusBadRequest
	}
	http.Error(w, err.Error(), code)
}
