package control

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/pairing"
)

// PairReply is what POST /ui/pair returns: the client name the code is for, one pairing URL per reachable
// listen address (non-loopback first), when the code expires, and whether the Host listens on loopback only.
type PairReply struct {
	Name    string    `json:"name"`
	URLs    []string  `json:"urls"`
	Expires time.Time `json:"expires"`
	// LoopbackOnly is true when every URL is a loopback address: no other device reaches them.
	LoopbackOnly bool `json:"loopback_only"`
}

// HandoffReply is what POST /ui/handoff returns: a code that pairs the browser it is handed to, with the web client
// of the given name, on this Host.
type HandoffReply struct {
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
}

// PairableName checks that a pairing code may be issued for name and says why not, with the HTTP status, when it may
// not: the name is invalid, or a client of another harness holds it. Consuming the code checks the second again.
func PairableName(keys *clients.Keys, name string) (status int, err error) {
	if !clients.ValidName(name) {
		return http.StatusBadRequest, fmt.Errorf("client name %q: use lowercase letters, digits and dashes", name)
	}
	for _, c := range keys.List() {
		if c.Name == name && c.Harness != "web" {
			return http.StatusConflict, fmt.Errorf("client %q already exists with harness %s", name, c.Harness)
		}
	}
	return 0, nil
}

// pairRoutes registers POST /ui/pair, which only the control socket reaches (the UI's allowlist does not include it),
// and the two routes a peer Host calls for a browser paired with it (peerOnlyRoutes): POST /ui/handoff issues a code
// for the browser a peer sends here, POST /ui/revoke removes a web client its peer removed.
func pairRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("POST /ui/handoff", func(w http.ResponseWriter, r *http.Request) {
		if d.Pairing == nil {
			writeError(w, http.StatusServiceUnavailable, fmt.Errorf("pairing is not configured"))
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &req) {
			return
		}
		if status, err := PairableName(d.Keys, req.Name); err != nil {
			writeError(w, status, err)
			return
		}
		code, expires := d.Pairing.CreateFor(req.Name, pairing.HandoffTTL)
		httpjson.Write(w, http.StatusOK, HandoffReply{Code: code, Expires: expires})
	})
	mux.HandleFunc("POST /ui/revoke", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &req) {
			return
		}
		removed, err := removeWebClient(d.Keys, req.Name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		httpjson.Write(w, http.StatusOK, map[string]bool{"removed": removed})
	})
	mux.HandleFunc("POST /ui/pair", func(w http.ResponseWriter, r *http.Request) {
		if d.Pairing == nil {
			writeError(w, http.StatusServiceUnavailable, fmt.Errorf("pairing is not configured"))
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &req) {
			return
		}
		if status, err := PairableName(d.Keys, req.Name); err != nil {
			writeError(w, status, err)
			return
		}
		addrs, loopbackOnly, err := ReachableListen(d.Host.Listen)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		code, expires := d.Pairing.Create(req.Name)
		urls := make([]string, 0, len(addrs))
		for _, a := range addrs {
			urls = append(urls, "http://"+a+"/ui/pair#code="+code)
		}
		httpjson.Write(w, http.StatusOK, PairReply{Name: req.Name, URLs: urls, Expires: expires, LoopbackOnly: loopbackOnly})
	})
}

// ReachableListen returns the concrete listen addresses, non-loopback first (a tailnet or LAN address is the one
// another device reaches), and whether only loopback ones are left. Wildcards (empty host, 0.0.0.0, ::) are skipped
// because no other device can reach them by that address.
func ReachableListen(listen []string) (addrs []string, loopbackOnly bool, err error) {
	var lan, loop []string
	for _, a := range listen {
		host, _, err := net.SplitHostPort(a)
		if err != nil {
			continue
		}
		ip := net.ParseIP(host)
		switch {
		case host == "" || (ip != nil && ip.IsUnspecified()):
			continue
		case host == "localhost" || (ip != nil && ip.IsLoopback()):
			loop = append(loop, a)
		default:
			lan = append(lan, a)
		}
	}
	addrs = append(lan, loop...)
	if len(addrs) == 0 {
		return nil, false, errors.New("no listen address to pair with: every configured address is a wildcard")
	}
	return addrs, len(lan) == 0, nil
}

// removeWebClient removes the web client name, and reports whether there was one. A client of another harness is
// never removed here: a peer's revoke reaches web clients only.
func removeWebClient(keys *clients.Keys, name string) (bool, error) {
	for _, c := range keys.List() {
		if c.Name != name || c.Harness != "web" {
			continue
		}
		if err := keys.Remove(name); err != nil && !errors.Is(err, clients.ErrNotFound) {
			return false, err
		}
		return true, nil
	}
	return false, nil
}
