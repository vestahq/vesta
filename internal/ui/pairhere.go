package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
)

// PairPeer is a Host of the Fleet in GET /ui/api/pair: where a browser paired with it can be sent from.
type PairPeer struct {
	Name string `json:"name"`
	UI   string `json:"ui"` // its own web UI
}

// PairInfo is the GET /ui/api/pair body, what the not-paired screen says. It needs no cookie.
type PairInfo struct {
	Host    string `json:"host"`    // this Host's name
	Address string `json:"address"` // the address the browser used to reach it
	// Local is true when the request comes from the Host itself (localOrigin): only then does the screen offer to pair
	// without the terminal, and the two POST routes below answer only then.
	Local bool `json:"local"`
	// Suggested is a client name nobody holds yet, built on the name the browser proposed.
	Suggested string `json:"suggested"`
	// Peers are the Hosts of the Fleet, which can hand this browser a pairing (apiHandoff on their side).
	Peers []PairPeer `json:"peers"`
}

// proxyHeaders are the headers a proxy in front of the Host adds; any of them, or a prefix in proxyPrefixes, makes a
// request not local, whatever its address says.
var proxyHeaders = map[string]bool{
	"forwarded": true, "x-real-ip": true, "via": true, "true-client-ip": true, "x-client-ip": true,
	"x-originating-ip": true,
}

var proxyPrefixes = []string{"x-forwarded-", "tailscale-", "cf-"}

// localOrigin reports whether r was made by a browser on the Host itself: it comes from a loopback address, names the
// Host by a loopback name, carries no proxy header, and is not a cross-site request. A reverse proxy or a tunnel on the
// Host also connects from loopback, but it adds its headers or keeps the name a remote browser typed; a page on
// another site that was pointed at 127.0.0.1 (DNS rebinding) names its own site in Host and Origin.
func localOrigin(r *http.Request) bool {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !ap.Addr().Unmap().IsLoopback() {
		return false
	}
	for k := range r.Header {
		k = strings.ToLower(k)
		if proxyHeaders[k] {
			return false
		}
		for _, p := range proxyPrefixes {
			if strings.HasPrefix(k, p) {
				return false
			}
		}
	}
	if !loopbackName(hostOnly(r.Host)) {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || u.Host != r.Host {
			return false
		}
	}
	return r.Header.Get("Sec-Fetch-Site") != "cross-site"
}

// hostOnly is the host part of a Host header, without port or brackets.
func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.Trim(hostport, "[]")
}

// loopbackName reports whether name is "localhost" or a loopback address.
func loopbackName(name string) bool {
	if strings.EqualFold(name, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(name)
	return err == nil && a.Unmap().IsLoopback()
}

// freeName is base, or base-2, base-3 and so on, the first name no client holds. A base that is not a legal name is
// "browser".
func freeName(keys *clients.Keys, base string) string {
	if !clients.ValidName(base) {
		base = "browser"
	}
	taken := map[string]bool{}
	for _, c := range keys.List() {
		taken[c.Name] = true
	}
	name := base
	for n := 2; taken[name]; n++ {
		suffix := "-" + strconv.Itoa(n)
		name = strings.TrimRight(base[:min(len(base), 64-len(suffix))], "-") + suffix
	}
	return name
}

// apiPairInfo is GET /ui/api/pair?name=<proposed client name>.
func (h *handler) apiPairInfo(w http.ResponseWriter, r *http.Request) {
	info := PairInfo{
		Host:      h.d.Host.Name,
		Address:   r.Host,
		Local:     localOrigin(r),
		Suggested: freeName(h.d.Keys, r.URL.Query().Get("name")),
		Peers:     []PairPeer{},
	}
	for _, p := range fleet.PeersOf(h.d.Fleet) {
		info.Peers = append(info.Peers, PairPeer{Name: p.Name, UI: peerUI(p)})
	}
	httpjson.Write(w, http.StatusOK, info)
}

// peerUI is the address of peer p's own web UI.
func peerUI(p fleet.Peer) string { return strings.TrimSuffix(p.URL, "/") + "/ui/" }

// localRequest decodes the {name} body of a route only the Host itself may call and checks its name; it replies and
// returns false when the request is not local, lacks the CSRF header, or names a client that may not be paired.
func (h *handler) localRequest(w http.ResponseWriter, r *http.Request) (name string, ok bool) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		httpjson.Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return "", false
	}
	if !localOrigin(r) {
		httpjson.Error(w, http.StatusForbidden, "pairing without the terminal works only from the Host itself")
		return "", false
	}
	if !csrfOK(w, r) {
		return "", false
	}
	var req struct {
		Name string `json:"name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, http.StatusBadRequest, "bad request body")
		return "", false
	}
	if status, err := control.PairableName(h.d.Keys, req.Name); err != nil {
		httpjson.Error(w, status, err.Error())
		return "", false
	}
	return req.Name, true
}

// apiPairLocal is POST /ui/api/pair/local: it pairs the browser that is on the Host itself, without a code.
func (h *handler) apiPairLocal(w http.ResponseWriter, r *http.Request) {
	name, ok := h.localRequest(w, r)
	if !ok {
		return
	}
	token, err := h.pair(name)
	if err != nil {
		pairError(w, err)
		return
	}
	setSession(w, token)
	httpjson.Write(w, http.StatusOK, map[string]string{"name": name})
}

// LinkReply is the POST /ui/api/pair/link body: what `vesta ui pair` prints, with the QR code as an SVG.
type LinkReply struct {
	Name         string    `json:"name"`
	URLs         []string  `json:"urls"`
	Expires      time.Time `json:"expires"`
	LoopbackOnly bool      `json:"loopback_only"`
	QR           string    `json:"qr"` // the first URL as an SVG
}

// apiPairLink is POST /ui/api/pair/link: a pairing link for another device, made from the Host itself.
func (h *handler) apiPairLink(w http.ResponseWriter, r *http.Request) {
	name, ok := h.localRequest(w, r)
	if !ok {
		return
	}
	addrs, loopbackOnly, err := control.ReachableListen(h.d.Host.Listen)
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	code, expires := h.d.Pairing.Create(name)
	urls := make([]string, len(addrs))
	for i, a := range addrs {
		urls[i] = "http://" + a + "/ui/pair#code=" + code
	}
	svg, err := qrSVG(urls[0])
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, err.Error())
		return
	}
	httpjson.Write(w, http.StatusOK, LinkReply{Name: name, URLs: urls, Expires: expires, LoopbackOnly: loopbackOnly, QR: svg})
}

// handoffTimeout bounds how long the peer takes to issue a code.
const handoffTimeout = 5 * time.Second

// apiHandoff is POST /ui/api/handoff {host}: a browser paired here asks to be paired with peer host. This Host asks the
// peer, with its key for it, for a one-minute code for a web client of the browser's own name, and returns the peer's
// pairing link; the page goes there and the peer sets its own cookie (ADR 0023).
func (h *handler) apiHandoff(w http.ResponseWriter, r *http.Request) {
	cl, ok := h.session(r)
	if !ok {
		httpjson.Error(w, http.StatusUnauthorized, "not paired")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		httpjson.Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !csrfOK(w, r) {
		return
	}
	var req struct {
		Host string `json:"host"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpjson.Error(w, http.StatusBadRequest, "bad request body")
		return
	}
	var peer fleet.Peer
	found := false
	for _, p := range fleet.PeersOf(h.d.Fleet) {
		if p.Name == req.Host {
			peer, found = p, true
		}
	}
	if !found {
		httpjson.Error(w, http.StatusNotFound, "no host "+req.Host+" in the Fleet")
		return
	}
	var reply control.HandoffReply
	err := h.peers.client.PostJSON(r.Context(), peer, h.d.Fleet.Token, peerapi.ControlPrefix+"/ui/handoff",
		map[string]string{"name": cl.Name}, handoffTimeout, &reply)
	if pe, isPeer := errors.AsType[*peerapi.Error](err); isPeer && pe.Kind == peerapi.KindStatus && strings.HasPrefix(pe.Status, "409") {
		httpjson.Error(w, http.StatusConflict, fmt.Sprintf("%s already has a client named %s that is not a browser; pair this one there from its terminal", peer.Name, cl.Name))
		return
	}
	if err != nil {
		control.WritePeerFailure(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]string{"url": peerUI(peer) + "pair#code=" + reply.Code})
}
