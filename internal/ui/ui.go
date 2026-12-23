// Package ui serves the web UI under /ui/: the embedded page and its assets, browser pairing, the subset of the
// control API that paired browsers may call under /ui/api/, and the same calls for a peer of the Fleet under
// /ui/api/hosts/{name}/ (Host switcher spec).
package ui

import (
	"context"
	"embed"
	"net/http"
	"strings"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/pairing"
)

//go:embed assets
var assets embed.FS

// Deps are what the UI needs. Control is the control API handler (control.Handler); the UI exposes an allowlisted
// part of it under /ui/api/. Stopping, when closed, cancels UI requests still waiting in the control handler (a
// POST /up waiting for readiness), so shutdown is not held up by them.
type Deps struct {
	Control  http.Handler
	Keys     *clients.Keys
	Pairing  *pairing.Codes
	Stopping <-chan struct{}
	Host     config.Host // this Host, first in GET /ui/api/hosts
	Fleet    Fleet       // the peers the switcher shows; nil means none
	Version  string      // vesta's version, shown for this Host
}

// csrfHeader must be sent with every non-GET request under /ui/api/.
const csrfHeader = "X-Vesta-UI"

type handler struct {
	d     Deps
	peers *peers
}

// Handler returns the /ui/ tree. Mount it at "/ui/" on every listener.
func Handler(d Deps) http.Handler {
	h := &handler{d: d, peers: newPeers()}
	mux := http.NewServeMux()
	mux.HandleFunc("/ui/pair", h.page)
	mux.HandleFunc("/ui/api/pair", h.pairAPI)
	mux.HandleFunc("/ui/api/pair/local", h.apiPairLocal)
	mux.HandleFunc("/ui/api/pair/link", h.apiPairLink)
	mux.HandleFunc("/ui/api/handoff", h.apiHandoff)
	mux.HandleFunc("/ui/api/hosts", h.hosts)
	mux.HandleFunc("/ui/api/hosts/", h.hostAPI)
	mux.HandleFunc("/ui/api/", h.api)
	mux.HandleFunc("/ui/", h.static)
	return secured(mux)
}

// page serves the single-page app. Deep links such as /ui/pair serve the same document.
func (h *handler) page(w http.ResponseWriter, r *http.Request) {
	serveFile(w, r, "index.html")
}

// static serves an embedded file, or index.html for /ui/ itself.
func (h *handler) static(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/ui/")
	if name == "" {
		name = "index.html"
	}
	serveFile(w, r, name)
}

func serveFile(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		httpjson.Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	serveAsset(w, r, name)
}

// api checks the cookie, then the CSRF header, then the allowlist. Allowed requests go to the control handler
// with the prefix removed, an authorizer that re-reads the cookie on each call, and a context that ends when
// Stopping closes.
func (h *handler) api(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.session(r); !ok {
		httpjson.Error(w, http.StatusUnauthorized, "not paired")
		return
	}
	if !csrfOK(w, r) {
		return
	}
	apiPath := strings.TrimPrefix(r.URL.Path, "/ui/api")
	if !control.UIRoute(r.Method, apiPath) {
		httpjson.Error(w, http.StatusNotFound, "no such route")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go func() {
		select {
		case <-h.d.Stopping:
			cancel()
		case <-ctx.Done():
		}
	}()
	inner := r.Clone(control.WithAuthorizer(ctx, func() bool {
		_, ok := h.session(r)
		return ok
	}))
	inner.URL.Path = apiPath
	inner.URL.RawPath = ""
	h.d.Control.ServeHTTP(w, inner)
}

// csrfOK reports whether a non-GET request carries the UI header. Otherwise it replies 403 and returns false.
func csrfOK(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Header.Get(csrfHeader) == "1" {
		return true
	}
	httpjson.Error(w, http.StatusForbidden, "missing "+csrfHeader+" header")
	return false
}
