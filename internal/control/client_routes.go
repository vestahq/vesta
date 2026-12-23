package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
)

// clientRoutes registers the client endpoints. Errors use writeError; replies use writeJSON.
func clientRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("POST /clients", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name    string `json:"name"`
			Harness string `json:"harness"`
		}
		if !decode(w, r, &req) {
			return
		}
		if _, err := d.Keys.Add(req.Name, req.Harness); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, clients.ErrInvalid) {
				status = http.StatusBadRequest
			}
			writeError(w, status, err)
			return
		}
		// The token is never returned; it is read from the key file on the host.
		httpjson.Write(w, http.StatusOK, map[string]string{"name": req.Name, "key_path": d.Keys.KeyPath(req.Name)})
	})
	mux.HandleFunc("POST /clients/sync", func(w http.ResponseWriter, r *http.Request) {
		if d.Harnesses == nil {
			writeError(w, http.StatusServiceUnavailable, fmt.Errorf("harness sync is not configured"))
			return
		}
		httpjson.Write(w, http.StatusOK, d.Harnesses.Sync())
	})
	mux.HandleFunc("GET /clients/check", func(w http.ResponseWriter, r *http.Request) {
		if d.Harnesses == nil {
			writeError(w, http.StatusServiceUnavailable, fmt.Errorf("harness sync is not configured"))
			return
		}
		httpjson.Write(w, http.StatusOK, d.Harnesses.Check())
	})
	// The reply lists the Harness files that still name the removed Client's key (named_in): removing a Client does
	// not rewrite them. A web client is removed on every peer too (ADR 0023): peers lists what each answered.
	mux.HandleFunc("DELETE /clients/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		named := []string{}
		if d.Harnesses != nil {
			named = append(named, d.Harnesses.Naming(name)...) // before the key file goes
		}
		web := false
		for _, c := range d.Keys.List() {
			web = web || (c.Name == name && c.Harness == "web")
		}
		err := d.Keys.Remove(name)
		notFound := errors.Is(err, clients.ErrNotFound)
		if err != nil && !notFound {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		// A client of another harness stays on this Host; a web client, or a name this Host never paired (it may have
		// been paired through another Host), is asked of every peer.
		peers := []PeerRevoke{}
		if web || notFound {
			peers = revokeOnPeers(r.Context(), d, name)
		}
		if notFound && !slices.ContainsFunc(peers, func(p PeerRevoke) bool { return p.Removed }) {
			writeError(w, http.StatusNotFound, err)
			return
		}
		httpjson.Write(w, http.StatusOK, map[string]any{"removed": name, "named_in": named, "peers": peers})
	})
}

// PeerRevoke is what one peer answered when a web client was removed: Removed when it had the client, Error when it
// could not be asked (the client stays on that Host until `vesta clients rm` runs there).
type PeerRevoke struct {
	Host    string `json:"host"`
	Removed bool   `json:"removed"`
	Error   string `json:"error,omitempty"`
}

// revokeTimeout bounds how long removing a web client waits for a peer.
const revokeTimeout = 5 * time.Second

// revokeOnPeers asks every peer to remove the web client name, in parallel, and says what each answered, in Fleet
// order.
func revokeOnPeers(ctx context.Context, d Deps, name string) []PeerRevoke {
	list := d.Fleet.Peers()
	out := make([]PeerRevoke, len(list))
	var wg sync.WaitGroup
	for i, p := range list {
		wg.Go(func() {
			var reply struct {
				Removed bool `json:"removed"`
			}
			err := d.Peers.PostJSON(ctx, p, d.Fleet.Token, peerapi.ControlPrefix+"/ui/revoke", map[string]string{"name": name},
				revokeTimeout, &reply)
			out[i] = PeerRevoke{Host: p.Name, Removed: reply.Removed}
			if err != nil {
				_, out[i].Error = peerapi.Classify(err)
			}
		})
	}
	wg.Wait()
	return out
}
